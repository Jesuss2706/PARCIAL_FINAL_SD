// Package servicio junta el arranque común de los servicios Go:
// identidad de la instancia, /health, registro en Consul y apagado ordenado.
// (Mismo flujo que los main.go del ejemplo sd-balanceo, extraído a una función.)
package servicio

import (
	"context"
	"log"
	"net/http"

	"unichat/comun/consul"
	"unichat/comun/web"
)

// Config describe cómo se registra la instancia.
type Config struct {
	Servicio  string   // nombre lógico en Consul, p. ej. ms-usuarios
	Etiquetas []string // etiquetas opcionales en Consul
	Registrar bool     // false = no se registra en Consul (p. ej. sistema-externo)
	// SinXInstance: no agregar la cabecera X-Instance (el gateway la deja
	// pasar desde el microservicio y pone la suya en X-Gateway).
	SinXInstance bool
}

// Ejecutar arranca el servidor HTTP con el mux dado y bloquea hasta SIGTERM.
// alApagar (opcional) se llama antes de cerrar.
func Ejecutar(cfg Config, inst *web.Instancia, mux *http.ServeMux, srvAjuste func(*http.Server), alApagar func(context.Context)) {
	puerto := web.EnvInt("PORT", 8080)
	inst.Registrar(mux)

	var cli *consul.Cliente
	if cfg.Registrar {
		cli = consul.NuevoCliente(web.Env("CONSUL_ADDR", "http://consul:8500"))
		ctx, cancelar := context.WithCancel(context.Background())
		defer cancelar()
		if err := cli.RegistrarConReintentos(ctx, consul.Registro{
			ID: inst.ID, Nombre: cfg.Servicio, Direccion: web.IPLocal(), Puerto: puerto,
			RutaSalud: "/health", Etiquetas: cfg.Etiquetas,
		}); err != nil {
			log.Fatalf("registro en Consul: %v", err)
		}
	}

	var h http.Handler = mux
	if !cfg.SinXInstance {
		h = inst.Middleware(mux)
	}
	srv := web.NuevoServidor(puerto, h)
	if srvAjuste != nil {
		srvAjuste(srv)
	}
	web.Ejecutar(srv, func(ctx context.Context) {
		if alApagar != nil {
			alApagar(ctx)
		}
		if cli != nil {
			if err := cli.DarDeBaja(ctx, inst.ID); err != nil {
				log.Printf("no se pudo dar de baja en Consul: %v", err)
			} else {
				log.Printf("dado de baja en Consul")
			}
		}
	})
}
