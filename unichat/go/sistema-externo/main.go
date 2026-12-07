// sistema-externo: servicio de auditoría que recibe el webhook del worker.
//
//   POST /webhook          recibe un evento; descarta duplicados por eventId
//   GET  /                 página con los eventos recibidos (se refresca sola)
//   GET  /api/eventos      lo mismo en JSON
//   POST /admin/fallar?n=3 las próximas n llamadas a /webhook responden 503
//                          (para demostrar reintentos y DLQ del worker)
//
// Si DISCORD_WEBHOOK_URL está definido, cada evento NUEVO se reenvía a un
// canal de Discord (los duplicados nunca llegan a Discord).
package main

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"unichat/comun/servicio"
	"unichat/comun/web"
)

// Evento es lo que envía el worker de notificaciones.
type Evento struct {
	EventID    string    `json:"eventId"`
	SalaID     int       `json:"salaId"`
	SalaNombre string    `json:"salaNombre"`
	Usuario    string    `json:"usuario"`
	Texto      string    `json:"texto"`
	Instancia  string    `json:"instancia"`
	Fecha      time.Time `json:"fecha"`
	RecibidoEn time.Time `json:"recibidoEn"`
	Discord    string    `json:"discord"` // pendiente | enviado | error | desactivado
}

// Almacen guarda los eventos en memoria, indexados por eventId.
type Almacen struct {
	mu         sync.RWMutex
	porID      map[string]*Evento
	orden      []*Evento
	duplicados atomic.Int64
	simulados  atomic.Int64
	porFallar  atomic.Int64
}

func NuevoAlmacen() *Almacen { return &Almacen{porID: map[string]*Evento{}} }

// Guardar devuelve false si el eventId ya existía (duplicado).
func (a *Almacen) Guardar(e *Evento) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.porID[e.EventID]; ok {
		return false
	}
	a.porID[e.EventID] = e
	a.orden = append(a.orden, e)
	return true
}

func (a *Almacen) MarcarDiscord(id, estado string) {
	a.mu.Lock()
	if e, ok := a.porID[id]; ok {
		e.Discord = estado
	}
	a.mu.Unlock()
}

// Lista devuelve copias, del más reciente al más antiguo.
func (a *Almacen) Lista() []Evento {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]Evento, 0, len(a.orden))
	for i := len(a.orden) - 1; i >= 0; i-- {
		out = append(out, *a.orden[i])
	}
	return out
}

func main() {
	inst := web.NuevaInstancia("sistema-externo")
	log.SetPrefix("[" + inst.ID + "] ")
	almacen := NuevoAlmacen()
	discord := NuevoDiscord(web.Env("DISCORD_WEBHOOK_URL", ""), almacen)

	mux := http.NewServeMux()

	mux.HandleFunc("POST /webhook", func(w http.ResponseWriter, r *http.Request) {
		// Falla simulada (para la demo de reintentos y DLQ).
		for {
			n := almacen.porFallar.Load()
			if n <= 0 {
				break
			}
			if almacen.porFallar.CompareAndSwap(n, n-1) {
				almacen.simulados.Add(1)
				log.Printf("falla simulada: respondo 503 (quedan %d)", n-1)
				web.Error(w, http.StatusServiceUnavailable, "falla simulada")
				return
			}
		}

		var e Evento
		if err := web.LeerJSONFlexible(r, &e); err != nil || e.EventID == "" {
			web.Error(w, http.StatusBadRequest, "evento inválido: falta eventId")
			return
		}
		e.RecibidoEn = time.Now()
		e.Discord = discord.EstadoInicial()
		if !almacen.Guardar(&e) {
			almacen.duplicados.Add(1)
			log.Printf("duplicado descartado: %s", e.EventID)
			web.JSON(w, http.StatusOK, map[string]any{"eventId": e.EventID, "duplicado": true})
			return
		}
		log.Printf("evento recibido %s: [%s] %s: %s", e.EventID, e.SalaNombre, e.Usuario, e.Texto)
		discord.Encolar(e)
		web.JSON(w, http.StatusCreated, map[string]any{"eventId": e.EventID, "duplicado": false})
	})

	mux.HandleFunc("GET /api/eventos", func(w http.ResponseWriter, r *http.Request) {
		web.JSON(w, http.StatusOK, map[string]any{
			"eventos":    almacen.Lista(),
			"duplicados": almacen.duplicados.Load(),
			"simulados":  almacen.simulados.Load(),
			"porFallar":  almacen.porFallar.Load(),
			"discord":    discord.Activo(),
		})
	})

	mux.HandleFunc("POST /admin/fallar", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil {
			n, _ = strconv.Atoi(r.FormValue("n"))
		}
		almacen.porFallar.Store(int64(max(0, n)))
		log.Printf("las próximas %d llamadas a /webhook fallarán", n)
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		web.JSON(w, http.StatusOK, map[string]any{"porFallar": n})
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		pagina(w, almacen, discord.Activo())
	})

	servicio.Ejecutar(servicio.Config{Servicio: "sistema-externo", Registrar: false}, inst, mux, nil, nil)
}
