#!/usr/bin/env bash
# Comandos para la sustentación, uno por criterio de la rúbrica.
# Uso: ./scripts/demo.sh <escenario>     (sin argumentos muestra la lista)
set -u
H=http://localhost:8080

case "${1:-}" in
  balanceo-usuarios) # Criterio 9: réplicas distintas de ms-usuarios responden
    curl -s -o /dev/null -X POST $H/api/usuarios -H 'Content-Type: application/json' -d '{"nombre":"demo"}'
    for i in $(seq 10); do
      curl -s -D - -o /dev/null $H/api/usuarios/demo | grep -i -E '^x-(gateway|instance)' | tr -d '\r' | tr '\n' ' '
      echo
    done ;;

  caida-replica) # Criterio 9: detener ms-usuarios-1 y seguir sin errores
    docker compose stop ms-usuarios-1
    for i in $(seq 20); do
      curl -s -o /dev/null -w '%{http_code} ' -D /tmp/h $H/api/usuarios/demo
      grep -i x-instance /tmp/h | tr -d '\r' | cut -d' ' -f2
      sleep 0.2
    done
    echo "Para volver a levantarla: docker compose start ms-usuarios-1" ;;

  balanceo-gateways) # Criterio 8: ver en http://localhost:8404/stats cómo se reparten las sesiones
    for i in $(seq 200); do curl -s -o /dev/null $H/api/salas; done
    echo "Abre http://localhost:8404/stats y mira la columna Sessions de gateway-1 y gateway-2" ;;

  caida-gateway) # Criterio 8: detener un gateway, verlo DOWN y seguir operando
    docker compose stop gateway-1
    for i in $(seq 20); do curl -s -o /dev/null -w '%{http_code} ' $H/api/salas; sleep 0.3; done
    echo; echo "gateway-1 aparece DOWN en http://localhost:8404/stats. Volver: docker compose start gateway-1" ;;

  caida-chat) # HU-09: detener el chat-server de un usuario; el navegador se reconecta a otro
    echo "Mira en la app (panel derecho) a qué chat-server está conectado cada usuario."
    read -rp "¿Qué instancia detengo? (chat-server-1/2/3): " inst
    docker compose stop "$inst"
    echo "Los clientes de $inst se reconectan solos a otra instancia. Volver: docker compose start $inst" ;;

  logs-chat) # HU-03 / criterio 1: logs de las 3 instancias (publicado en una, entregado en otras)
    docker compose logs -f --since 1m chat-server-1 chat-server-2 chat-server-3 ;;

  presencia) # HU-04 / HU-05: ver las claves con TTL en Redis
    watch -n 1 "docker compose exec -T redis sh -c 'for k in \$(redis-cli --scan --pattern \"presence:*\") \$(redis-cli --scan --pattern \"typing:*\"); do echo \"\$k = \$(redis-cli get \$k)  ttl=\$(redis-cli ttl \$k)\"; done'" ;;

  worker-caido) # Criterio 5: con el worker detenido los mensajes se acumulan en la cola
    docker compose stop worker-notificaciones
    echo "Envía algunos mensajes en la app y mira q.notificaciones en http://localhost:15672/#/queues"
    read -rp "Enter para volver a levantar el worker... "
    docker compose start worker-notificaciones
    docker compose logs -f --since 10s worker-notificaciones ;;

  reintentos) # Criterio 6: el sistema externo falla 3 veces → el worker reintenta (1, 2, 4 s) y lo logra
    curl -s -X POST 'http://localhost:8090/admin/fallar?n=3'; echo
    echo "Envía un mensaje en la app y mira:"
    docker compose logs -f --since 5s worker-notificaciones ;;

  dlq) # Criterio 6: fallan los 5 intentos → el evento va a q.notificaciones.dlq
    curl -s -X POST 'http://localhost:8090/admin/fallar?n=20'; echo
    echo "Envía un mensaje, espera ~15 s y mira q.notificaciones.dlq en http://localhost:15672/#/queues"
    echo "Al terminar: curl -X POST 'http://localhost:8090/admin/fallar?n=0'"
    docker compose logs -f --since 5s worker-notificaciones ;;

  duplicado) # Criterio 6 / HU-08: el sistema externo descarta duplicados por eventId
    for i in 1 2; do
      curl -s -X POST http://localhost:8090/webhook -H 'Content-Type: application/json' \
        -d '{"eventId":"11111111-2222-3333-4444-555555555555","salaId":1,"salaNombre":"demo","usuario":"profe","texto":"evento repetido"}'
      echo
    done ;;

  *)
    echo "Uso: ./scripts/demo.sh <escenario>"
    awk -F') # ' '/^  [a-z-]+\) # /{ sub(/^  /, "", $1); printf "  %-20s %s\n", $1, $2 }' "$0" ;;
esac
