package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Consumir lee q.historial con ACK MANUAL:
//   - guardado (o duplicado ya guardado) → Ack (sale de la cola)
//   - JSON inválido                      → Nack sin reencolar → q.historial.dlq
//   - error de base de datos             → Nack reencolando (se reintenta)
//
// Si RabbitMQ se cae o reinicia, se reconecta. Mientras ms-historial está
// detenido los mensajes se acumulan en la cola (es durable) y se procesan al volver.
func Consumir(ctx context.Context, url, cola string, db *sql.DB) {
	for ctx.Err() == nil {
		if err := consumirUnaVez(ctx, url, cola, db); err != nil && ctx.Err() == nil {
			log.Printf("[rabbit] %v; reconectando en 3 s", err)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func consumirUnaVez(ctx context.Context, url, cola string, db *sql.DB) error {
	conn, err := amqp.Dial(url)
	if err != nil {
		return err
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := ch.Qos(10, 0, false); err != nil {
		return err
	}
	// La topología (exchange, colas y DLQ) la declara RabbitMQ al arrancar
	// con rabbitmq/definitions.json; aquí solo se consume.
	entregas, err := ch.Consume(cola, "ms-historial", false /* autoAck */, false, false, false, nil)
	if err != nil {
		return err
	}
	log.Printf("[rabbit] consumiendo %s (ack manual)", cola)

	cerrada := conn.NotifyClose(make(chan *amqp.Error, 1))
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-cerrada:
			if e == nil {
				return nil
			}
			return e
		case d, ok := <-entregas:
			if !ok {
				return nil
			}
			procesar(ctx, db, d)
		}
	}
}

func procesar(ctx context.Context, db *sql.DB, d amqp.Delivery) {
	var m Mensaje
	if err := json.Unmarshal(d.Body, &m); err != nil || m.EventID == "" || m.SalaID == 0 {
		log.Printf("[rabbit] mensaje inválido → DLQ: %s", string(d.Body))
		_ = d.Nack(false, false)
		return
	}
	nuevo, err := Guardar(ctx, db, m)
	if err != nil {
		log.Printf("[rabbit] error guardando %s: %v → se reintenta", m.EventID, err)
		time.Sleep(time.Second)
		_ = d.Nack(false, true)
		return
	}
	if nuevo {
		log.Printf("[rabbit] guardado %s sala=%d de %s (vía %s)", m.EventID, m.SalaID, m.Usuario, m.Instancia)
	} else {
		log.Printf("[rabbit] %s ya estaba guardado (duplicado ignorado)", m.EventID)
	}
	_ = d.Ack(false)
}
