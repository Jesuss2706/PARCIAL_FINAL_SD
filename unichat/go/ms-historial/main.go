// ms-historial: consume q.historial (RabbitMQ) para persistir cada mensaje
// y expone el historial paginado de una sala.
package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"strconv"
	"time"

	"unichat/comun/bd"
	"unichat/comun/servicio"
	"unichat/comun/web"
)

const esquema = `
CREATE TABLE IF NOT EXISTS mensajes (
    event_id   UUID PRIMARY KEY,           -- idempotencia: el mismo evento no se guarda dos veces
    sala_id    INT NOT NULL,
    usuario    VARCHAR(20) NOT NULL,
    texto      TEXT NOT NULL,
    instancia  VARCHAR(40) NOT NULL,       -- chat-server que recibió el mensaje
    fecha      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mensajes_sala_fecha ON mensajes (sala_id, fecha DESC);`

// Mensaje es el evento que publica el chat-server en el exchange chat.events.
type Mensaje struct {
	EventID   string    `json:"eventId"`
	SalaID    int       `json:"salaId"`
	Usuario   string    `json:"usuario"`
	Texto     string    `json:"texto"`
	Instancia string    `json:"instancia"`
	Fecha     time.Time `json:"fecha"`
}

func main() {
	inst := web.NuevaInstancia("ms-historial")
	log.SetPrefix("[" + inst.ID + "] ")
	db := bd.Abrir(web.Env("DATABASE_URL", "postgres://unichat:unichat@localhost:5432/historial?sslmode=disable"), esquema)

	ctx, cancelar := context.WithCancel(context.Background())
	defer cancelar()
	go Consumir(ctx, web.Env("RABBITMQ_URL", "amqp://unichat:unichat123@localhost:5672/"),
		web.Env("COLA_HISTORIAL", "q.historial"), db)

	mux := http.NewServeMux()

	// GET /historial/salas/{id}?pagina=0&tamano=50
	// pagina 0 = los 50 más recientes; pagina 1 = los 50 anteriores, etc.
	// Dentro de cada página los mensajes van del más viejo al más nuevo.
	mux.HandleFunc("GET /historial/salas/{id}", func(w http.ResponseWriter, r *http.Request) {
		salaID, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || salaID <= 0 {
			web.Error(w, http.StatusBadRequest, "id de sala inválido")
			return
		}
		pagina := max(0, atoi(r.URL.Query().Get("pagina"), 0))
		tamano := min(100, max(1, atoi(r.URL.Query().Get("tamano"), 50)))

		var total int
		if err := db.QueryRowContext(r.Context(), `SELECT count(*) FROM mensajes WHERE sala_id = $1`, salaID).Scan(&total); err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		filas, err := db.QueryContext(r.Context(), `
			SELECT event_id, sala_id, usuario, texto, instancia, fecha FROM (
			    SELECT * FROM mensajes WHERE sala_id = $1
			    ORDER BY fecha DESC, event_id DESC LIMIT $2 OFFSET $3
			) t ORDER BY fecha ASC, event_id ASC`, salaID, tamano, pagina*tamano)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer filas.Close()
		mensajes := []Mensaje{}
		for filas.Next() {
			var m Mensaje
			if err := filas.Scan(&m.EventID, &m.SalaID, &m.Usuario, &m.Texto, &m.Instancia, &m.Fecha); err == nil {
				mensajes = append(mensajes, m)
			}
		}
		web.JSON(w, http.StatusOK, map[string]any{
			"salaId":   salaID,
			"pagina":   pagina,
			"tamano":   tamano,
			"total":    total,
			"hayMas":   (pagina+1)*tamano < total,
			"mensajes": mensajes,
		})
	})

	servicio.Ejecutar(servicio.Config{Servicio: "ms-historial", Registrar: true}, inst, mux, nil,
		func(context.Context) { cancelar() })
}

// Guardar persiste un mensaje; si el eventId ya existe no hace nada.
func Guardar(ctx context.Context, db *sql.DB, m Mensaje) (nuevo bool, err error) {
	res, err := db.ExecContext(ctx, `
		INSERT INTO mensajes (event_id, sala_id, usuario, texto, instancia, fecha)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (event_id) DO NOTHING`,
		m.EventID, m.SalaID, m.Usuario, m.Texto, m.Instancia, m.Fecha)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func atoi(s string, porDefecto int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return porDefecto
}
