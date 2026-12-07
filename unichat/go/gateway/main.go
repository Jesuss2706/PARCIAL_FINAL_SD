// gateway: API Gateway de UniChat. Enruta por prefijo y balancea entre las
// réplicas sanas de cada servicio (descubiertas en Consul).
//
// Basado en el gateway del ejemplo sd-balanceo. Cambios:
//   - rutas de UniChat (/api/usuarios, /api/salas, /api/historial, /ws, /)
//   - soporte de WebSocket (Socket.IO) hacia los chat-server
//   - reintento en otra réplica si la elegida no responde (ver proxy.go)
package main

import (
	"context"
	"net/http"

	"unichat/comun/consul"
	"unichat/comun/servicio"
	"unichat/comun/web"
)

func main() {
	inst := web.NuevaInstancia("api-gateway")
	configurarLog(inst.ID)

	ctx, cancelar := context.WithCancel(context.Background())
	defer cancelar()
	cliConsul := consul.NuevoCliente(web.Env("CONSUL_ADDR", "http://consul:8500"))

	gw := NuevoGateway(inst.ID, cliConsul, []Ruta{
		// Prefijo público      Servicio en Consul                     ¿Quitar /api?
		{Prefijo: "/api/usuarios", Servicio: web.Env("USUARIOS_SERVICE", "ms-usuarios"), QuitarApi: true},
		{Prefijo: "/api/salas", Servicio: web.Env("SALAS_SERVICE", "ms-salas"), QuitarApi: true},
		{Prefijo: "/api/historial", Servicio: web.Env("HISTORIAL_SERVICE", "ms-historial"), QuitarApi: true},
		// Socket.IO usa /ws/?EIO=4&transport=websocket&usuario=ana
		{Prefijo: "/ws", Servicio: web.Env("CHAT_SERVICE", "chat-server")},
	}, web.Env("WEB_URL", "http://web:80"))
	gw.Iniciar(ctx)

	mux := http.NewServeMux()
	mux.Handle("/", gw)
	// Para la demo: qué réplicas sanas ve este gateway en este momento.
	mux.HandleFunc("GET /gateway/instancias", func(w http.ResponseWriter, r *http.Request) {
		web.JSON(w, http.StatusOK, map[string]any{"gateway": inst.ID, "servicios": gw.Estado()})
	})

	servicio.Ejecutar(servicio.Config{Servicio: "api-gateway", Registrar: true, Etiquetas: []string{"gateway"}, SinXInstance: true},
		inst, mux,
		func(srv *http.Server) {
			// Sin límites de lectura/escritura: las conexiones WebSocket duran horas.
			srv.ReadTimeout = 0
			srv.WriteTimeout = 0
		},
		func(context.Context) { cancelar() })
}
