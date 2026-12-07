// Package web (tomado del ejemplo sd-balanceo, con ajustes menores) reúne lo que todos los servicios necesitan para exponer HTTP:
// respuestas JSON, lectura de cuerpos, servidor con apagado ordenado,
// configuración por variables de entorno e identidad de la instancia.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// Cabeceras usadas en todo el sistema para observar el balanceo.
const (
	HeaderInstancia = "X-Instance" // instancia del microservicio que respondió
	HeaderGateway   = "X-Gateway"  // instancia del API gateway que enrutó
)

// ── Respuestas ───────────────────────────────────────────────────────────

// JSON escribe v como JSON con el código de estado indicado.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// Error escribe un error en formato JSON.
func Error(w http.ResponseWriter, status int, mensaje string) {
	JSON(w, status, map[string]string{"error": mensaje})
}

// LeerJSON lee un cuerpo JSON (máx. 1 MB) rechazando campos desconocidos.
func LeerJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("cuerpo JSON inválido: %w", err)
	}
	return nil
}

// LeerJSONFlexible lee un cuerpo JSON (máx. 1 MB) ignorando campos extra
// (útil para webhooks, donde el emisor puede mandar más datos).
func LeerJSONFlexible(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return fmt.Errorf("cuerpo JSON inválido: %w", err)
	}
	return nil
}

// ── Configuración ────────────────────────────────────────────────────────

// Env devuelve la variable de entorno o un valor por defecto.
func Env(clave, porDefecto string) string {
	if v := os.Getenv(clave); v != "" {
		return v
	}
	return porDefecto
}

// EnvInt devuelve la variable de entorno como entero o un valor por defecto.
func EnvInt(clave string, porDefecto int) int {
	if v, err := strconv.Atoi(os.Getenv(clave)); err == nil {
		return v
	}
	return porDefecto
}

// ── Servidor ─────────────────────────────────────────────────────────────

// NuevoServidor crea un servidor HTTP con tiempos límite razonables.
func NuevoServidor(puerto int, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + strconv.Itoa(puerto),
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// Ejecutar arranca el servidor y espera SIGINT/SIGTERM. Antes de cerrar
// llama a alApagar (por ejemplo, para darse de baja en Consul) y luego
// termina las peticiones en curso.
func Ejecutar(srv *http.Server, alApagar func(context.Context)) {
	errCh := make(chan error, 1)
	go func() {
		log.Printf("escuchando en %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		log.Fatalf("error del servidor: %v", err)
	case s := <-sig:
		log.Printf("señal %v recibida, apagando", s)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if alApagar != nil {
		alApagar(ctx)
	}
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("apagado forzado: %v", err)
	}
}
