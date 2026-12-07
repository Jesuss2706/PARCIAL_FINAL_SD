package main

import (
	"html/template"
	"log"
	"net/http"
)

var plantilla = template.Must(template.New("p").Parse(`<!doctype html>
<html lang="es"><head><meta charset="utf-8">
<meta http-equiv="refresh" content="2">
<title>Sistema externo · UniChat</title>
<style>
 body{font-family:system-ui,sans-serif;margin:24px;background:#f6f7f9;color:#1d2330}
 h1{margin:0 0 4px} .sub{color:#5b6475;margin:0 0 16px}
 .tarjetas{display:flex;gap:12px;margin:12px 0 18px;flex-wrap:wrap}
 .t{background:#fff;border:1px solid #dde1e8;border-radius:10px;padding:10px 16px;min-width:140px}
 .t b{display:block;font-size:24px}
 table{border-collapse:collapse;width:100%;background:#fff;border:1px solid #dde1e8}
 th,td{padding:7px 10px;border-bottom:1px solid #eef0f4;text-align:left;font-size:14px;vertical-align:top}
 th{background:#eef1f6} code{font-size:12px;color:#4a5568}
 .enviado{color:#1a7f37}.error{color:#c62828}.pendiente{color:#b26a00}.desactivado{color:#8a93a3}
 form{display:inline-flex;gap:6px;align-items:center}
 button{padding:6px 12px;border-radius:6px;border:1px solid #c62828;background:#fff;color:#c62828;cursor:pointer}
</style></head><body>
<h1>Sistema externo (auditoría)</h1>
<p class="sub">Recibe el webhook <code>POST /webhook</code> del worker de notificaciones. Los duplicados se descartan por <code>eventId</code>. La página se actualiza cada 2 s.</p>
<div class="tarjetas">
 <div class="t">Eventos únicos<b>{{len .Eventos}}</b></div>
 <div class="t">Duplicados descartados<b>{{.Duplicados}}</b></div>
 <div class="t">Fallas simuladas<b>{{.Simulados}}</b></div>
 <div class="t">Discord<b style="font-size:16px">{{if .Discord}}activado{{else}}desactivado{{end}}</b></div>
</div>
<p><form method="post" action="/admin/fallar">
 Simular caída: las próximas <input name="n" type="number" value="5" min="0" style="width:60px"> llamadas responden 503
 <button>Aplicar</button> {{if gt .PorFallar 0}}<span class="error">(faltan {{.PorFallar}})</span>{{end}}
</form></p>
<table><tr><th>Recibido</th><th>eventId</th><th>Sala</th><th>Usuario</th><th>Mensaje</th><th>Instancia</th><th>Discord</th></tr>
{{range .Eventos}}<tr>
 <td>{{.RecibidoEn.Format "15:04:05"}}</td><td><code>{{.EventID}}</code></td>
 <td>{{if .SalaNombre}}{{.SalaNombre}}{{else}}#{{.SalaID}}{{end}}</td><td>{{.Usuario}}</td>
 <td>{{.Texto}}</td><td>{{.Instancia}}</td><td class="{{.Discord}}">{{.Discord}}</td>
</tr>{{else}}<tr><td colspan="7" style="color:#8a93a3">Todavía no llegan eventos.</td></tr>{{end}}
</table></body></html>`))

func pagina(w http.ResponseWriter, a *Almacen, discord bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	err := plantilla.Execute(w, map[string]any{
		"Eventos":    a.Lista(),
		"Duplicados": a.duplicados.Load(),
		"Simulados":  a.simulados.Load(),
		"PorFallar":  a.porFallar.Load(),
		"Discord":    discord,
	})
	if err != nil {
		log.Printf("error en la plantilla: %v", err)
	}
}
