// Package consul (tomado del ejemplo sd-balanceo) implementa registro y descubrimiento de servicios con
// Consul usando solo su API HTTP (sin dependencias externas), y un
// balanceador round robin del lado del cliente.
package consul

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Cliente es un cliente mínimo de la API HTTP de Consul.
type Cliente struct {
	addr string
	http *http.Client
}

// NuevoCliente crea el cliente. addr es, por ejemplo, http://consul:8500.
func NuevoCliente(addr string) *Cliente {
	return &Cliente{
		addr: strings.TrimRight(addr, "/"),
		// Debe superar el tiempo de espera de las blocking queries (30 s).
		http: &http.Client{Timeout: 45 * time.Second},
	}
}

// Registro describe una instancia que se da de alta en Consul.
type Registro struct {
	ID        string // único por instancia, p. ej. cursos-1
	Nombre    string // nombre lógico del servicio, p. ej. ms-cursos
	Direccion string // IP alcanzable por Consul y por los clientes
	Puerto    int
	RutaSalud string // p. ej. /health
	Etiquetas []string
}

// Registrar da de alta la instancia con un health check HTTP cada 2 s.
func (c *Cliente) Registrar(ctx context.Context, r Registro) error {
	cuerpo := map[string]any{
		"ID":      r.ID,
		"Name":    r.Nombre,
		"Address": r.Direccion,
		"Port":    r.Puerto,
		"Tags":    r.Etiquetas,
		"Meta":    map[string]string{"instancia": r.ID},
		"Check": map[string]any{
			"HTTP":     fmt.Sprintf("http://%s:%d%s", r.Direccion, r.Puerto, r.RutaSalud),
			"Interval": "2s",
			"Timeout":  "1s",
			// Si la instancia muere sin darse de baja, Consul la elimina
			// del catálogo tras 1 minuto en estado crítico.
			"DeregisterCriticalServiceAfter": "1m",
		},
	}
	return c.put(ctx, "/v1/agent/service/register", cuerpo)
}

// RegistrarConReintentos reintenta mientras Consul arranca.
func (c *Cliente) RegistrarConReintentos(ctx context.Context, r Registro) error {
	var err error
	for intento := 1; intento <= 30; intento++ {
		if err = c.Registrar(ctx, r); err == nil {
			log.Printf("registrado en Consul como %s (%s) en %s:%d", r.ID, r.Nombre, r.Direccion, r.Puerto)
			return nil
		}
		log.Printf("Consul no disponible (intento %d/30): %v", intento, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return err
}

// DarDeBaja elimina la instancia del catálogo (apagado ordenado).
func (c *Cliente) DarDeBaja(ctx context.Context, id string) error {
	return c.put(ctx, "/v1/agent/service/deregister/"+url.PathEscape(id), nil)
}

func (c *Cliente) put(ctx context.Context, ruta string, cuerpo any) error {
	var body io.Reader
	if cuerpo != nil {
		b, err := json.Marshal(cuerpo)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.addr+ruta, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("consul respondió %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// Instancia es un destino sano devuelto por Consul.
type Instancia struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// sanas hace una blocking query: Consul no responde hasta que cambie la
// lista de instancias sanas (o pasen 30 s). Así el balanceador se entera
// de altas y caídas casi de inmediato sin consultar en bucle.
func (c *Cliente) sanas(ctx context.Context, servicio string, indice uint64) ([]Instancia, uint64, error) {
	u := fmt.Sprintf("%s/v1/health/service/%s?passing=true&wait=30s&index=%d",
		c.addr, url.PathEscape(servicio), indice)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("consul respondió %d", resp.StatusCode)
	}

	var entradas []struct {
		Node struct {
			Address string
		}
		Service struct {
			ID      string
			Address string
			Port    int
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&entradas); err != nil {
		return nil, 0, err
	}

	lista := make([]Instancia, 0, len(entradas))
	for _, e := range entradas {
		dir := e.Service.Address
		if dir == "" {
			dir = e.Node.Address
		}
		lista = append(lista, Instancia{
			ID:  e.Service.ID,
			URL: fmt.Sprintf("http://%s:%d", dir, e.Service.Port),
		})
	}
	sort.Slice(lista, func(i, j int) bool { return lista[i].ID < lista[j].ID })

	nuevo, _ := strconv.ParseUint(resp.Header.Get("X-Consul-Index"), 10, 64)
	return lista, nuevo, nil
}

// ErrSinInstancias indica que el servicio no tiene instancias sanas.
var ErrSinInstancias = errors.New("no hay instancias sanas disponibles")
