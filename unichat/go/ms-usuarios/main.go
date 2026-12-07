// ms-usuarios: registro y consulta de usuarios (mínimo 2 réplicas).
// Cada respuesta dice qué réplica la atendió (campo "instancia" y cabecera
// X-Instance), para demostrar el balanceo dentro del gateway.
package main

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"unichat/comun/bd"
	"unichat/comun/servicio"
	"unichat/comun/web"
)

const esquema = `
CREATE TABLE IF NOT EXISTS usuarios (
    nombre     VARCHAR(20) PRIMARY KEY,
    creado_en  TIMESTAMPTZ NOT NULL DEFAULT now()
);`

var nombreValido = regexp.MustCompile(`^[A-Za-z0-9_áéíóúÁÉÍÓÚñÑ]{3,20}$`)

type Usuario struct {
	Nombre    string    `json:"nombre"`
	CreadoEn  time.Time `json:"creadoEn"`
	Instancia string    `json:"instancia"`
}

func main() {
	inst := web.NuevaInstancia("ms-usuarios")
	log.SetPrefix("[" + inst.ID + "] ")
	db := bd.Abrir(web.Env("DATABASE_URL", "postgres://unichat:unichat@localhost:5432/usuarios?sslmode=disable"), esquema)

	mux := http.NewServeMux()

	// POST /usuarios {"nombre":"ana"} → 201, o 409 si ya existe (HU-01)
	mux.HandleFunc("POST /usuarios", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Nombre string `json:"nombre"`
		}
		if err := web.LeerJSON(r, &in); err != nil {
			web.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		nombre := strings.TrimSpace(in.Nombre)
		if !nombreValido.MatchString(nombre) {
			web.Error(w, http.StatusBadRequest, "el nombre debe tener de 3 a 20 letras, números o _")
			return
		}
		u := Usuario{Nombre: nombre, Instancia: inst.ID}
		err := db.QueryRowContext(r.Context(),
			`INSERT INTO usuarios (nombre) VALUES ($1) RETURNING creado_en`, nombre).Scan(&u.CreadoEn)
		if bd.EsDuplicado(err) {
			log.Printf("registro rechazado: %q ya existe (409)", nombre)
			web.JSON(w, http.StatusConflict, map[string]string{
				"error": "el nombre de usuario ya está registrado", "instancia": inst.ID,
			})
			return
		}
		if err != nil {
			log.Printf("error registrando %q: %v", nombre, err)
			web.Error(w, http.StatusInternalServerError, "no se pudo registrar")
			return
		}
		log.Printf("usuario registrado: %s", nombre)
		web.JSON(w, http.StatusCreated, u)
	})

	// GET /usuarios/{nombre} → 200 con la réplica que respondió, o 404
	mux.HandleFunc("GET /usuarios/{nombre}", func(w http.ResponseWriter, r *http.Request) {
		nombre := r.PathValue("nombre")
		u := Usuario{Instancia: inst.ID}
		err := db.QueryRowContext(r.Context(),
			`SELECT nombre, creado_en FROM usuarios WHERE nombre = $1`, nombre).Scan(&u.Nombre, &u.CreadoEn)
		if errors.Is(err, sql.ErrNoRows) {
			web.JSON(w, http.StatusNotFound, map[string]string{"error": "usuario no encontrado", "instancia": inst.ID})
			return
		}
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		log.Printf("consulta de usuario %s", nombre)
		web.JSON(w, http.StatusOK, u)
	})

	// GET /usuarios → lista de usuarios registrados
	mux.HandleFunc("GET /usuarios", func(w http.ResponseWriter, r *http.Request) {
		filas, err := db.QueryContext(r.Context(), `SELECT nombre, creado_en FROM usuarios ORDER BY nombre`)
		if err != nil {
			web.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer filas.Close()
		lista := []Usuario{}
		for filas.Next() {
			u := Usuario{Instancia: inst.ID}
			if err := filas.Scan(&u.Nombre, &u.CreadoEn); err == nil {
				lista = append(lista, u)
			}
		}
		web.JSON(w, http.StatusOK, map[string]any{"usuarios": lista, "instancia": inst.ID})
	})

	servicio.Ejecutar(servicio.Config{Servicio: "ms-usuarios", Registrar: true}, inst, mux, nil, nil)
}
