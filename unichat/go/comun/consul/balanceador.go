package consul

// Basado en el balanceador del ejemplo sd-balanceo. Cambio principal: además
// de la lista de instancias sanas que entrega Consul, se lleva una lista de
// instancias "sospechosas" (fallaron hace poco al reenviarles una petición).
// Así, en la ventana de 2–4 s que tarda Consul en detectar una caída, el
// gateway ya no envía tráfico a la instancia muerta y reintenta en otra.

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// TiempoSospecha es cuánto se evita una instancia después de un fallo de red.
const TiempoSospecha = 5 * time.Second

// Balanceador mantiene la lista de instancias sanas de UN servicio
// (alimentada por Consul) y elige destino con round robin.
type Balanceador struct {
	servicio string
	consul   *Cliente

	mu          sync.RWMutex
	instancias  []Instancia
	sospechosas map[string]time.Time // id → hasta cuándo se evita

	siguiente atomic.Uint64
}

// NuevoBalanceador crea un balanceador para el servicio indicado.
func NuevoBalanceador(c *Cliente, servicio string) *Balanceador {
	return &Balanceador{servicio: servicio, consul: c, sospechosas: map[string]time.Time{}}
}

// Servicio devuelve el nombre lógico del servicio balanceado.
func (b *Balanceador) Servicio() string { return b.servicio }

// Observar actualiza la lista de instancias hasta que se cancele ctx.
// Debe ejecutarse en su propia goroutine.
func (b *Balanceador) Observar(ctx context.Context) {
	var indice uint64
	for ctx.Err() == nil {
		lista, nuevo, err := b.consul.sanas(ctx, b.servicio, indice)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[balanceador %s] error consultando Consul: %v", b.servicio, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if nuevo < indice { // recomendación de Consul: si el índice retrocede, reiniciar
			nuevo = 0
		}
		indice = nuevo
		b.actualizar(lista)
	}
}

func (b *Balanceador) actualizar(lista []Instancia) {
	b.mu.Lock()
	cambio := !iguales(b.instancias, lista)
	b.instancias = lista
	b.mu.Unlock()
	if cambio {
		ids := make([]string, len(lista))
		for i, inst := range lista {
			ids[i] = inst.ID
		}
		log.Printf("[balanceador %s] instancias sanas: %v", b.servicio, ids)
	}
}

// Siguiente devuelve la próxima instancia según round robin, saltando las
// que estén en excluir (ya se intentaron en esta petición) y las sospechosas.
// Si todas son sospechosas, igual devuelve una (mejor intentar que fallar).
func (b *Balanceador) Siguiente(excluir map[string]bool) (Instancia, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := len(b.instancias)
	if n == 0 {
		return Instancia{}, fmt.Errorf("%s: %w", b.servicio, ErrSinInstancias)
	}
	ahora := time.Now()
	inicio := b.siguiente.Add(1) - 1
	var respaldo *Instancia
	for k := 0; k < n; k++ {
		inst := b.instancias[(inicio+uint64(k))%uint64(n)]
		if excluir[inst.ID] {
			continue
		}
		if hasta, ok := b.sospechosas[inst.ID]; ok && ahora.Before(hasta) {
			if respaldo == nil {
				c := inst
				respaldo = &c
			}
			continue
		}
		return inst, nil
	}
	if respaldo != nil {
		return *respaldo, nil
	}
	return Instancia{}, fmt.Errorf("%s: %w", b.servicio, ErrSinInstancias)
}

// MarcarFallida evita la instancia durante TiempoSospecha.
func (b *Balanceador) MarcarFallida(id string) {
	b.mu.Lock()
	b.sospechosas[id] = time.Now().Add(TiempoSospecha)
	b.mu.Unlock()
}

// Instancias devuelve una copia de la lista actual.
func (b *Balanceador) Instancias() []Instancia {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]Instancia(nil), b.instancias...)
}

func iguales(a, b []Instancia) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
