# UniChat · Chat distribuido y microservicios

Parcial final de **Sistemas Distribuidos** (Unicauca). UniChat es un chat por salas con:

- **dos niveles de balanceo**: HAProxy reparte entre 2 API gateways, y cada gateway reparte entre las réplicas de los servicios, que descubre en Consul;
- **3 microservicios** con su propia base PostgreSQL;
- **3 servidores de chat**, conectados entre sí con Redis pub/sub;
- **RabbitMQ**, que desacopla el historial y las notificaciones (Telegram y un sistema externo que reenvía a Discord).

```bash
cp .env.example .env        # llenar TELEGRAM_TOKEN, TELEGRAM_CHAT_ID y DISCORD_WEBHOOK_URL
docker compose up -d --build
```

| Qué | Dónde |
|---|---|
| Aplicación (Angular) | http://localhost:8080 |
| Estadísticas de HAProxy | http://localhost:8404/stats |
| Consul (réplicas registradas) | http://localhost:8500 |
| RabbitMQ (colas) | http://localhost:15672 · usuario `unichat` / `unichat123` |
| Sistema externo (eventos recibidos) | http://localhost:8090 |

> Para probar con dos usuarios a la vez, abre la app en dos ventanas (o una normal y otra de incógnito). Cada pestaña guarda su propio usuario.

---

## Arquitectura

```
navegador ─► haproxy :8080 ─► gateway-1 | gateway-2 ─┬─► ms-usuarios-1 | ms-usuarios-2 ─► pg-usuarios
              (stats :8404)    (réplicas vía Consul) ├─► ms-salas ──────────────────────► pg-salas
                                                     ├─► ms-historial ──────────────────► pg-historial
                                                     ├─► chat-server-1 | 2 | 3 ◄──► redis
                                                     └─► web (Angular + nginx)       │ pub/sub chat:sala:{id}
                                                                                     │ presence / typing (TTL)
              chat-server ──publica──► rabbitmq: chat.events (fanout)
                                          ├─► q.historial ──────► ms-historial (persiste)
                                          └─► q.notificaciones ─► worker ─┬─► Bot API de Telegram
                                                    │ (fallos)            └─► sistema-externo ─► Discord
                                                    └─► chat.events.dlx ─► q.notificaciones.dlq
```

| Contenedor | Tecnología | Réplicas | Responsabilidad |
|---|---|---|---|
| `haproxy` | HAProxy 2.9 | 1 | Reparte HTTP y WebSocket entre los 2 gateways; health check a `/health` |
| `gateway-1`, `gateway-2` | Go | 2 | Enruta por prefijo y balancea (round robin) entre las réplicas sanas que reporta Consul; si una réplica no responde, reintenta en otra |
| `consul` | Consul 1.19 | 1 | Registro y descubrimiento de servicios |
| `ms-usuarios-1`, `-2` | Go + PostgreSQL | 2 | Registro (409 si el nombre está repetido) y consulta de usuarios |
| `ms-salas` | Go + PostgreSQL | 1 | Salas, membresía y bandera de notificación |
| `ms-historial` | Go + PostgreSQL | 1 | Consume `q.historial` (ack manual) y expone el historial paginado |
| `chat-server-1/2/3` | Node.js + Socket.IO | 3 | WebSocket, pub/sub en Redis, claves TTL, publicación en RabbitMQ |
| `redis` | Redis 7 | 1 | Broker externo: pub/sub, presencia y «escribiendo» |
| `rabbitmq` | RabbitMQ 3.13 | 1 | Exchange `chat.events`, colas durables y DLQ (en `rabbitmq/definitions.json`) |
| `worker-notificaciones` | Node.js | 1 | Webhooks a Telegram y al sistema externo, con reintentos y DLQ |
| `sistema-externo` | Go | 1 | Recibe `POST /webhook`, descarta duplicados por `eventId`, muestra los eventos y reenvía los nuevos a Discord |
| `web` | Angular 19 + nginx | 1 | Interfaz de usuario |
| `pg-usuarios`, `pg-salas`, `pg-historial` | PostgreSQL 16 | 1 c/u | Una base por microservicio, con los datos en RAM (`tmpfs`) |

### Rutas del gateway

| Ruta | Destino |
|---|---|
| `POST /api/usuarios`, `GET /api/usuarios/{nombre}` | ms-usuarios (el prefijo `/api` se quita al reenviar) |
| `/api/salas/**` | ms-salas: `GET /api/salas?usuario=`, `POST /api/salas`, `GET /api/salas/{id}`, `POST /api/salas/{id}/miembros`, `PATCH /api/salas/{id}/notificaciones` |
| `/api/historial/**` | ms-historial: `GET /api/historial/salas/{id}?pagina=0&tamano=50` |
| `/ws/**` | chat-server (Socket.IO; el usuario va en el handshake: `/ws/?usuario=ana`) |
| `/` | frontend Angular |
| `GET /gateway/instancias` | réplicas sanas que ve ese gateway (útil en la demo) |

Cada respuesta trae `X-Gateway` (qué gateway enrutó) y `X-Instance` (qué réplica respondió). `ms-usuarios` también devuelve el campo `"instancia"` en el cuerpo.

### Cómo funciona el chat en tiempo real

1. El navegador abre un WebSocket. La conexión pasa por HAProxy y un gateway hasta un `chat-server` (round robin).
2. Al entrar a una sala, ese chat-server hace `SUBSCRIBE chat:sala:{id}`, pero solo si es su primer cliente en esa sala (lleva un contador por sala).
3. Al enviar un mensaje, el chat-server le asigna un `eventId` (UUID) y hace dos cosas:
   - `PUBLISH chat:sala:{id}`: todas las instancias suscritas lo entregan a sus clientes.
   - lo publica en el exchange `chat.events`, de donde lo toman el historial y el worker.
4. **Presencia.** El cliente envía un latido cada 10 s y el servidor hace `SET presence:{usuario} {instancia} EX 30`.
5. **«Escribiendo».** El cliente avisa como máximo una vez por segundo y el servidor hace `SET typing:{sala}:{usuario} 1 EX 3`.
6. Redis corre con `notify-keyspace-events Ex`. Cuando una clave expira, avisa a los chat-servers y estos actualizan la lista de en línea y el indicador de «escribiendo».
7. No se usan sesiones pegajosas (solo transporte WebSocket, sin long-polling). Si un chat-server cae, el cliente se reconecta a otro, vuelve a unirse a sus salas y recarga el historial.

---

## ¿Qué se tomó de los ejemplos?

| Pieza | Origen |
|---|---|
| `haproxy/haproxy.cfg` | **Ejemplo sd-balanceo**. Se agregó `timeout tunnel` para WebSocket y `retries`/`redispatch`; las estadísticas quedaron en `/stats`. |
| `go/comun/web`, `go/comun/consul/cliente.go` | **Ejemplo sd-balanceo**, copiados con ajustes menores |
| `go/comun/consul/balanceador.go` | **Ejemplo sd-balanceo**. Se agregó que una réplica que falla queda «sospechosa» 5 s. |
| `go/gateway` | **Ejemplo sd-balanceo** (`proxy.go`). Se agregaron las rutas de UniChat, WebSocket, el reintento en otra réplica y el frontend. |
| Dockerfile Go con una sola imagen y 5 binarios | **Ejemplo sd-balanceo** |
| `chat-server` | **Ejemplo de chat grupal**, pasado de Java a Node: la publicación en Redis y en RabbitMQ y el «escribiendo» con TTL. Se agregaron salas, la suscripción dinámica por sala y la presencia. |
| `worker-notificaciones` | **Ejemplo de chat grupal** (`workertelegram`): clasificación de errores de Telegram, backoff exponencial y `retry_after`. Se agregaron ack manual, el segundo webhook y la DLQ. |
| `ms-usuarios`, `ms-salas`, `ms-historial`, `sistema-externo`, frontend Angular | Nuevos |

---

## Configurar Telegram y Discord

**Telegram.** Escribe a `@BotFather`, usa `/newbot` y copia el token en `TELEGRAM_TOKEN`. Agrega el bot al grupo, escribe algo y abre `https://api.telegram.org/bot<TOKEN>/getUpdates`; el `chat.id` (empieza por `-100…`) va en `TELEGRAM_CHAT_ID`. Solo se notifican las salas que tengan **🔔 Telegram activo**, que se activa al crear la sala o con el botón de la cabecera.

**Discord.** En el canal, entra a Editar canal → Integraciones → Webhooks → Nuevo webhook → Copiar URL, y pégala en `DISCORD_WEBHOOK_URL`. El sistema externo reenvía a Discord **solo los eventos nuevos** (los duplicados no llegan), como un embed con sala, usuario, instancia y `eventId`.

Si una de estas variables queda vacía, el sistema funciona igual: el worker omite Telegram y el sistema externo no reenvía a Discord. Los dos lo dejan escrito en el log.

---

## Guía de la demostración (rúbrica)

`./scripts/demo.sh` sin argumentos lista los escenarios.

| # | Criterio | Cómo mostrarlo |
|---|---|---|
| 1 | Chat con 3 instancias y Redis | Dos ventanas. El panel derecho muestra a qué chat-server está conectado cada uno; si coinciden, recarga una de ellas. Envía un mensaje y corre `./scripts/demo.sh logs-chat`: aparece `mensaje … → PUBLISH chat:sala:N` en una instancia y `entregado …` en la otra. |
| 2 | Redis como broker externo | Contenedor `redis` aparte, configurado por variables (`REDIS_URL`), con canales `chat:sala:{id}` y `chat:presencia` |
| 3 | TTL de presencia | `./scripts/demo.sh presencia` muestra `presence:*` con su TTL. Cierra una pestaña y el usuario sale de «En línea» en 30 s o menos. |
| 4 | TTL de «escribiendo» | Escribe en una ventana: en la otra aparece «X está escribiendo…» y desaparece unos 3 s después de dejar de teclear |
| 5 | RabbitMQ y worker | `./scripts/demo.sh worker-caido`: los mensajes se acumulan en `q.notificaciones` y se procesan al volver el worker. El ack es manual y las colas son durables. |
| 6 | Webhooks, reintentos, DLQ, idempotencia | `./scripts/demo.sh reintentos`, `./scripts/demo.sh dlq` y `./scripts/demo.sh duplicado`. Revisa el grupo de Telegram, el canal de Discord y http://localhost:8090. |
| 7 | Gateway y microservicios | Todas las rutas de la tabla funcionan a través de `localhost:8080` |
| 8 | Balanceo antes del gateway | `./scripts/demo.sh balanceo-gateways`, luego abre http://localhost:8404/stats. Después `./scripts/demo.sh caida-gateway`: el gateway aparece DOWN y todo sigue respondiendo. |
| 9 | Balanceo dentro del gateway | `./scripts/demo.sh balanceo-usuarios` (alternan `ms-usuarios-1` y `-2`), luego `./scripts/demo.sh caida-replica`: todas las respuestas son 200, sin errores |
| 10 | Despliegue | `docker compose up -d --build` desde cero |
| 11 | Funcionalidad | Registro (y 409 si el nombre está repetido), crear sala, unirse, chatear, historial con «Cargar mensajes anteriores» |
| HU-09 | Caída de una instancia | `./scripts/demo.sh caida-chat`: la ventana muestra «reconectando…», pasa a otra instancia y la conversación sigue |

---

## Estructura

```
unichat/
├── docker-compose.yml   .env.example
├── haproxy/haproxy.cfg
├── rabbitmq/            definitions.json (exchange, colas, DLQ, usuario) + rabbitmq.conf
├── go/                  una sola imagen con los 5 binarios
│   ├── comun/           web, consul (cliente + balanceador), bd, servicio
│   ├── gateway/  ms-usuarios/  ms-salas/  ms-historial/  sistema-externo/
├── chat-server/         Node.js + Socket.IO + ioredis + amqplib
├── worker-notificaciones/
├── web/                 Angular 19 (ng serve usa proxy.conf.json → localhost:8080)
└── scripts/demo.sh
```

## Reparto sugerido para la sustentación

1. HAProxy, API gateway y Consul (criterios 8 y 9)
2. Microservicios y bases de datos (criterio 7, HU-01, HU-02, HU-06)
3. chat-server, Redis, presencia y «escribiendo» (criterios 1 a 4, HU-09)
4. RabbitMQ, worker, sistema externo, Telegram y Discord (criterios 5 y 6)
