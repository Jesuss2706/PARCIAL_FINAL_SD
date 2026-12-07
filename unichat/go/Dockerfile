# Una sola imagen con los cinco binarios Go (truco del ejemplo sd-balanceo):
# gateway, ms-usuarios, ms-salas, ms-historial y sistema-externo.
# Cada servicio de docker-compose elige cuál ejecutar con "command".

FROM golang:1.23-alpine AS build
WORKDIR /src
COPY . .
# go mod tidy descarga lib/pq y amqp091-go y genera go.sum (requiere internet).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod tidy && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ \
      ./gateway ./ms-usuarios ./ms-salas ./ms-historial ./sistema-externo

FROM alpine:3.20
# wget (de busybox) se usa en los healthchecks de docker-compose.
COPY --from=build /out/ /app/
EXPOSE 8080
