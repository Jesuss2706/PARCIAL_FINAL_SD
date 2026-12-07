// ms-salas: crear, listar y unirse a salas, y la bandera de notificación
// (si está activa, el worker envía los mensajes de la sala a Telegram).
package main

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"unichat/comun/bd"
	"unichat/comun/servicio"
	"unichat/comun/web"
)

const esquema = `
CREATE TABLE IF NOT EXISTS salas (
    id         SERIAL PRIMARY KEY,
    nombre     VARCHAR(40) NOT NULL UNIQUE,
    creador    VARCHAR(20) NOT NULL,
    notificar  BOOLEAN NOT NULL DEFAULT false,
    creada_en  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS miembros (
    sala_id    INT NOT NULL REFERENCES salas(id) ON DELETE CASCADE,
    usuario    VARCHAR(20) NOT NULL,
    unido_en   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (sala_id, usuario)
);`

type Sala struct {
	ID        int       `json:"id"`
	Nombre    string    `json:"nombre"`
	Creador   string    `json:"creador"`
	Notificar bool      `json:"notificar"`
	CreadaEn  time.Time `json:"creadaEn"`
	Miembros  int       `json:"miembros"`
	EsMiembro bool      `json:"esMiembro"`
}

func main() {
	inst := web.NuevaInstancia("ms-salas")
	log.SetPrefix("[" + inst.ID + "] ")
	db := bd.Abrir(web.Env("DATABASE_URL", "postgres://unichat:unichat@localhost:5432/salas?sslmode=disable"), esquema)

	mux := http.NewServeMux()

	// POST /salas {"nombre":"Distribuidos","creador":"ana","notificar":true}
	// El creador queda unido a la sala automáticamente.
	mux.HandleFunc("POST /salas", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Nombre    string `json:"nombre"`
			Creador   string `json:"creador"`
			Notificar bool   `json:"notificar"`
		}
		if err := web.LeerJSON(r, &in); err != nil {
			web.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		in.Nombre, in.Creador = strings.TrimSpace(in.Nombre), strings.TrimSpace(in.Creador)
		if len([]rune(in.Nombre)) < 2 || len([]rune(in.Nombre)) > 40 || in.Creador == "" {
			web.Error(w, http.StatusBadRequest, "la sala necesita un nombre (2 a 40 caracteres) y un creador")
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer tx.Rollback()
		s := Sala{Nombre: in.Nombre, Creador: in.Creador, Notificar: in.Notificar, Miembros: 1, EsMiembro: true}
		err = tx.QueryRowContext(r.Context(),
			`INSERT INTO salas (nombre, creador, notificar) VALUES ($1, $2, $3) RETURNING id, creada_en`,
			s.Nombre, s.Creador, s.Notificar).Scan(&s.ID, &s.CreadaEn)
		if bd.EsDuplicado(err) {
			web.Error(w, http.StatusConflict, "ya existe una sala con ese nombre")
			return
		}
		if err == nil {
			_, err = tx.ExecContext(r.Context(), `INSERT INTO miembros (sala_id, usuario) VALUES ($1, $2)`, s.ID, s.Creador)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		log.Printf("sala creada: #%d %q por %s (notificar=%v)", s.ID, s.Nombre, s.Creador, s.Notificar)
		web.JSON(w, http.StatusCreated, s)
	})

	// GET /salas?usuario=ana → todas las salas; esMiembro dice si ana está unida
	mux.HandleFunc("GET /salas", func(w http.ResponseWriter, r *http.Request) {
		usuario := r.URL.Query().Get("usuario")
		filas, err := db.QueryContext(r.Context(), `
			SELECT s.id, s.nombre, s.creador, s.notificar, s.creada_en,
			       (SELECT count(*) FROM miembros m WHERE m.sala_id = s.id),
			       EXISTS (SELECT 1 FROM miembros m WHERE m.sala_id = s.id AND m.usuario = $1)
			FROM salas s ORDER BY s.id`, usuario)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer filas.Close()
		lista := []Sala{}
		for filas.Next() {
			var s Sala
			if err := filas.Scan(&s.ID, &s.Nombre, &s.Creador, &s.Notificar, &s.CreadaEn, &s.Miembros, &s.EsMiembro); err == nil {
				lista = append(lista, s)
			}
		}
		web.JSON(w, http.StatusOK, map[string]any{"salas": lista, "instancia": inst.ID})
	})

	// GET /salas/{id} → una sala (lo usa el worker para saber si notificar)
	mux.HandleFunc("GET /salas/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idSala(w, r)
		if !ok {
			return
		}
		var s Sala
		err := db.QueryRowContext(r.Context(), `
			SELECT s.id, s.nombre, s.creador, s.notificar, s.creada_en,
			       (SELECT count(*) FROM miembros m WHERE m.sala_id = s.id)
			FROM salas s WHERE s.id = $1`, id).
			Scan(&s.ID, &s.Nombre, &s.Creador, &s.Notificar, &s.CreadaEn, &s.Miembros)
		if errors.Is(err, sql.ErrNoRows) {
			web.Error(w, http.StatusNotFound, "sala no encontrada")
			return
		}
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		web.JSON(w, http.StatusOK, s)
	})

	// GET /salas/{id}/miembros
	mux.HandleFunc("GET /salas/{id}/miembros", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idSala(w, r)
		if !ok {
			return
		}
		filas, err := db.QueryContext(r.Context(), `SELECT usuario FROM miembros WHERE sala_id = $1 ORDER BY usuario`, id)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer filas.Close()
		miembros := []string{}
		for filas.Next() {
			var u string
			if filas.Scan(&u) == nil {
				miembros = append(miembros, u)
			}
		}
		web.JSON(w, http.StatusOK, map[string]any{"salaId": id, "miembros": miembros})
	})

	// POST /salas/{id}/miembros {"usuario":"bruno"} → unirse (idempotente)
	mux.HandleFunc("POST /salas/{id}/miembros", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idSala(w, r)
		if !ok {
			return
		}
		var in struct {
			Usuario string `json:"usuario"`
		}
		if err := web.LeerJSON(r, &in); err != nil || strings.TrimSpace(in.Usuario) == "" {
			web.Error(w, http.StatusBadRequest, "falta el usuario")
			return
		}
		res, err := db.ExecContext(r.Context(), `
			INSERT INTO miembros (sala_id, usuario)
			SELECT id, $2 FROM salas WHERE id = $1
			ON CONFLICT DO NOTHING`, id, strings.TrimSpace(in.Usuario))
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// O la sala no existe, o el usuario ya era miembro.
			var existe bool
			_ = db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM salas WHERE id = $1)`, id).Scan(&existe)
			if !existe {
				web.Error(w, http.StatusNotFound, "sala no encontrada")
				return
			}
		} else {
			log.Printf("%s se unió a la sala #%d", in.Usuario, id)
		}
		web.JSON(w, http.StatusOK, map[string]any{"salaId": id, "usuario": in.Usuario, "unido": true})
	})

	// PATCH /salas/{id}/notificaciones {"notificar":true}
	mux.HandleFunc("PATCH /salas/{id}/notificaciones", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idSala(w, r)
		if !ok {
			return
		}
		var in struct {
			Notificar bool `json:"notificar"`
		}
		if err := web.LeerJSON(r, &in); err != nil {
			web.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		res, err := db.ExecContext(r.Context(), `UPDATE salas SET notificar = $2 WHERE id = $1`, id, in.Notificar)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			web.Error(w, http.StatusNotFound, "sala no encontrada")
			return
		}
		log.Printf("sala #%d: notificar=%v", id, in.Notificar)
		web.JSON(w, http.StatusOK, map[string]any{"salaId": id, "notificar": in.Notificar})
	})

	servicio.Ejecutar(servicio.Config{Servicio: "ms-salas", Registrar: true}, inst, mux, nil, nil)
}

func idSala(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		web.Error(w, http.StatusBadRequest, "id de sala inválido")
		return 0, false
	}
	return id, true
}
