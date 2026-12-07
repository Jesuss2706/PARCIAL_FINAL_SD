// Proxy inverso del API Gateway (basado en proxy.go del ejemplo sd-balanceo).
package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"unichat/comun/consul"
	"unichat/comun/web"
)

// MaxIntentos: si una réplica no responde, se prueba con otra (hasta 3).
const MaxIntentos = 3

// Ruta asocia un prefijo público con un servicio registrado en Consul.
// Con QuitarApi, /api/usuarios/ana se reenvía como /usuarios/ana.
type Ruta struct {
	Prefijo   string
	Servicio  string
	QuitarApi bool
}

type ruta struct {
	Ruta
	balanceador *consul.Balanceador
}

// Gateway es un http.Handler que actúa como proxy inverso.
type Gateway struct {
	id         string
	rutas      []ruta
	web        *url.URL // frontend Angular (nginx), destino fijo
	transporte *http.Transport
}

func NuevoGateway(id string, cli *consul.Cliente, rutas []Ruta, webURL string) *Gateway {
	destinoWeb, err := url.Parse(webURL)
	if err != nil {
		log.Fatalf("WEB_URL inválida: %v", err)
	}
	g := &Gateway{
		id:  id,
		web: destinoWeb,
		transporte: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          400,
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
	for _, r := range rutas {
		r.Prefijo = strings.TrimRight(r.Prefijo, "/")
		g.rutas = append(g.rutas, ruta{Ruta: r, balanceador: consul.NuevoBalanceador(cli, r.Servicio)})
	}
	return g
}

// Iniciar arranca la observación de Consul para cada servicio.
func (g *Gateway) Iniciar(ctx context.Context) {
	for _, r := range g.rutas {
		go r.balanceador.Observar(ctx)
	}
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(web.HeaderGateway, g.id)

	rt := g.buscar(r.URL.Path)
	if rt == nil {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			web.Error(w, http.StatusNotFound, "ruta no definida en el gateway")
			return
		}
		// Todo lo que no es /api ni /ws es el frontend.
		g.reenviarWeb(w, r)
		return
	}

	esWebSocket := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")

	// Se guarda el cuerpo para poder repetir la petición en otra réplica.
	var cuerpo []byte
	if r.Body != nil && r.Body != http.NoBody {
		var err error
		cuerpo, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			web.Error(w, http.StatusRequestEntityTooLarge, "cuerpo demasiado grande")
			return
		}
	}

	intentadas := map[string]bool{}
	var ultimoErr error
	for intento := 1; intento <= MaxIntentos; intento++ {
		destino, err := rt.balanceador.Siguiente(intentadas)
		if err != nil {
			if ultimoErr == nil {
				ultimoErr = err
			}
			break
		}
		intentadas[destino.ID] = true
		if cuerpo != nil {
			r.Body = io.NopCloser(bytes.NewReader(cuerpo))
			r.ContentLength = int64(len(cuerpo))
		}

		if esWebSocket {
			log.Printf("WebSocket de %q → %s", r.URL.Query().Get("usuario"), destino.ID)
		}
		var fallo error
		g.proxy(rt, destino, &fallo).ServeHTTP(w, r)
		if fallo == nil {
			return
		}
		// La réplica no respondió (caída o reiniciándose): se evita unos
		// segundos y se intenta con la siguiente.
		ultimoErr = fallo
		rt.balanceador.MarcarFallida(destino.ID)
		log.Printf("réplica %s no respondió (%v); intento %d/%d", destino.ID, fallo, intento, MaxIntentos)
	}
	web.JSON(w, http.StatusServiceUnavailable, map[string]string{
		"error":    "ninguna réplica disponible",
		"servicio": rt.Servicio,
		"detalle":  errString(ultimoErr),
	})
}

func (g *Gateway) buscar(ruta string) *ruta {
	for i := range g.rutas {
		p := g.rutas[i].Prefijo
		if ruta == p || strings.HasPrefix(ruta, p+"/") {
			return &g.rutas[i]
		}
	}
	return nil
}

// proxy arma un proxy inverso hacia una réplica. Los errores de transporte
// (no se pudo conectar o no hubo respuesta) se guardan en *fallo sin escribir
// nada al cliente, para que ServeHTTP pueda reintentar en otra réplica.
func (g *Gateway) proxy(rt *ruta, destino consul.Instancia, fallo *error) *httputil.ReverseProxy {
	objetivo, _ := url.Parse(destino.URL)
	return &httputil.ReverseProxy{
		Transport:     g.transporte,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(objetivo)
			if rt.QuitarApi {
				pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api")
				pr.Out.URL.RawPath = ""
			}
			pr.SetXForwarded()
			pr.Out.Header.Set(web.HeaderGateway, g.id)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return // el cliente cerró la conexión
			}
			*fallo = err
		},
	}
}

// reenviarWeb sirve el frontend Angular desde el contenedor web (nginx).
func (g *Gateway) reenviarWeb(w http.ResponseWriter, r *http.Request) {
	p := &httputil.ReverseProxy{
		Transport: g.transporte,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(g.web)
			pr.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			web.Error(w, http.StatusBadGateway, "frontend no disponible: "+err.Error())
		},
	}
	p.ServeHTTP(w, r)
}

// Estado describe las réplicas sanas que el gateway ve por servicio.
func (g *Gateway) Estado() map[string][]consul.Instancia {
	estado := make(map[string][]consul.Instancia, len(g.rutas))
	for _, r := range g.rutas {
		estado[r.Servicio] = r.balanceador.Instancias()
	}
	return estado
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func configurarLog(id string) {
	log.SetOutput(os.Stdout)
	log.SetPrefix("[" + id + "] ")
}
