package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// Discord reenvía los eventos nuevos a un webhook de Discord, uno a la vez
// (respeta el límite de peticiones) y con reintentos:
//   - 429                  → espera retry_after y reintenta
//   - 5xx / error de red   → espera creciente (1, 2, 4, 8 s) y reintenta
//   - otro 4xx             → error permanente (URL mala o webhook borrado)
type Discord struct {
	url     string
	cola    chan Evento
	almacen *Almacen
	http    *http.Client
}

func NuevoDiscord(url string, a *Almacen) *Discord {
	d := &Discord{url: strings.TrimSpace(url), cola: make(chan Evento, 1000), almacen: a,
		http: &http.Client{Timeout: 10 * time.Second}}
	if d.Activo() {
		log.Printf("reenvío a Discord activado")
		go d.bucle()
	} else {
		log.Printf("DISCORD_WEBHOOK_URL vacío: no se reenvía a Discord")
	}
	return d
}

func (d *Discord) Activo() bool { return d.url != "" }

func (d *Discord) EstadoInicial() string {
	if d.Activo() {
		return "pendiente"
	}
	return "desactivado"
}

func (d *Discord) Encolar(e Evento) {
	if !d.Activo() {
		return
	}
	select {
	case d.cola <- e:
	default:
		log.Printf("cola de Discord llena; %s no se reenvía", e.EventID)
		d.almacen.MarcarDiscord(e.EventID, "error")
	}
}

func (d *Discord) bucle() {
	for e := range d.cola {
		estado := "error"
		for intento := 1; intento <= 5; intento++ {
			espera, permanente, err := d.enviar(e)
			if err == nil {
				estado = "enviado"
				log.Printf("reenviado a Discord: %s (intento %d)", e.EventID, intento)
				break
			}
			if permanente || intento == 5 {
				log.Printf("Discord falló para %s: %v", e.EventID, err)
				break
			}
			if espera == 0 {
				espera = time.Duration(1<<(intento-1)) * time.Second
			}
			log.Printf("Discord: %v; reintento en %s", err, espera)
			time.Sleep(espera)
		}
		d.almacen.MarcarDiscord(e.EventID, estado)
	}
}

func (d *Discord) enviar(e Evento) (espera time.Duration, permanente bool, err error) {
	texto := e.Texto
	if len([]rune(texto)) > 1900 {
		texto = string([]rune(texto)[:1900]) + "…"
	}
	cuerpo, _ := json.Marshal(map[string]any{
		"username": "UniChat",
		"embeds": []map[string]any{{
			"title":       "💬 Sala: " + nombreSala(e),
			"description": texto,
			"color":       5793266,
			"fields": []map[string]any{
				{"name": "Usuario", "value": e.Usuario, "inline": true},
				{"name": "Instancia", "value": e.Instancia, "inline": true},
			},
			"footer":    map[string]string{"text": "eventId: " + e.EventID},
			"timestamp": e.Fecha.UTC().Format(time.RFC3339),
		}},
	})
	sep := "?"
	if strings.Contains(d.url, "?") {
		sep = "&"
	}
	resp, err := d.http.Post(d.url+sep+"wait=true", "application/json", bytes.NewReader(cuerpo))
	if err != nil {
		return 0, false, fmt.Errorf("error de red: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))

	switch {
	case resp.StatusCode == 200 || resp.StatusCode == 204:
		return 0, false, nil
	case resp.StatusCode == 429:
		var r struct {
			RetryAfter float64 `json:"retry_after"`
		}
		_ = json.Unmarshal(body, &r)
		return time.Duration((r.RetryAfter + 0.1) * float64(time.Second)), false, fmt.Errorf("429 límite de Discord")
	case resp.StatusCode >= 500:
		return 0, false, fmt.Errorf("Discord respondió %d", resp.StatusCode)
	default:
		return 0, true, fmt.Errorf("Discord respondió %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
}

func nombreSala(e Evento) string {
	if e.SalaNombre != "" {
		return e.SalaNombre
	}
	return fmt.Sprintf("#%d", e.SalaID)
}
