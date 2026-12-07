// Package bd abre la conexión a PostgreSQL (database/sql + lib/pq),
// esperando a que la base esté lista y creando el esquema si no existe.
package bd

import (
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/lib/pq"
)

// Abrir conecta con reintentos (la base puede tardar en arrancar) y ejecuta esquema.
func Abrir(url, esquema string) *sql.DB {
	db, err := sql.Open("postgres", url)
	if err != nil {
		log.Fatalf("configuración de base de datos inválida: %v", err)
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	for intento := 1; ; intento++ {
		if err = db.Ping(); err == nil {
			break
		}
		if intento == 60 {
			log.Fatalf("la base de datos no respondió: %v", err)
		}
		log.Printf("esperando a PostgreSQL (intento %d/60): %v", intento, err)
		time.Sleep(time.Second)
	}
	// Dos réplicas que arrancan a la vez pueden chocar al crear las mismas
	// tablas; se reintenta unas veces (CREATE ... IF NOT EXISTS es idempotente).
	for intento := 1; ; intento++ {
		if _, err = db.Exec(esquema); err == nil {
			break
		}
		if intento == 5 {
			log.Fatalf("no se pudo crear el esquema: %v", err)
		}
		time.Sleep(time.Duration(intento) * 300 * time.Millisecond)
	}
	log.Printf("conectado a PostgreSQL")
	return db
}

// EsDuplicado indica si err es una violación de llave única (código 23505).
func EsDuplicado(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}
