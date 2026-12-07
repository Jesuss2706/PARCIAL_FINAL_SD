// chat-server de UniChat (Node.js + Socket.IO). Se levantan 3 instancias.
//
// Eventos que recibe del cliente:
//   unirse {salaId}            entra a la sala (y se suscribe a chat:sala:{id} si hace falta)
//   salir {salaId}
//   mensaje {salaId, texto}    publica en Redis (tiempo real) y en RabbitMQ (historial y webhooks)
//   escribiendo {salaId}       SET typing:{sala}:{usuario} EX 3 (máx. 1 escritura por segundo)
//   latido                     SET presence:{usuario} EX 30 (el cliente lo manda cada 10 s)
//
// Eventos que envía al cliente:
//   bienvenida {instancia}     a qué chat-server quedó conectado
//   mensaje {...evento}
//   escribiendo {salaId, usuario, activo}
//   presencia [{usuario, instancia}]
import http from 'node:http';
import { randomUUID } from 'node:crypto';
import { Server } from 'socket.io';
import { config, log } from './config.js';
import * as redis from './redis.js';
import { iniciarRabbit, publicarEvento } from './rabbit.js';
import { registrarEnConsul, darDeBajaEnConsul } from './consul.js';

const NOMBRE_VALIDO = /^[A-Za-z0-9_áéíóúÁÉÍÓÚñÑ]{3,20}$/;
const sala = (id) => `sala:${id}`;

// ── HTTP: health check para Consul y Docker ─────────────────────────────
const servidor = http.createServer((req, res) => {
  if (req.url === '/health' || req.url === '/info') {
    res.writeHead(200, { 'Content-Type': 'application/json', 'X-Instance': config.instancia });
    return res.end(JSON.stringify({ estado: 'ok', instancia: config.instancia, clientes: io.engine.clientsCount }));
  }
  res.writeHead(404).end();
});

// Solo transporte WebSocket: sin long-polling no hacen falta sesiones pegajosas
// (el enunciado lo pide: el estado vive en Redis y cualquier instancia sirve).
const io = new Server(servidor, {
  path: '/ws',
  transports: ['websocket'],
  cors: { origin: true },
  pingInterval: 10000,
  pingTimeout: 5000,
});

// ── Redis → clientes locales ─────────────────────────────────────────────
let presenciaProgramada = null;
function emitirPresencia() {
  // Agrupa varios cambios seguidos en un solo envío.
  if (presenciaProgramada) return;
  presenciaProgramada = setTimeout(async () => {
    presenciaProgramada = null;
    try {
      io.emit('presencia', await redis.enLinea());
    } catch (e) {
      log(`error leyendo presencia: ${e.message}`);
    }
  }, 150);
}

await redis.iniciarRedis({
  alMensajeSala(salaId, datos) {
    const destinatarios = io.sockets.adapter.rooms.get(sala(salaId))?.size ?? 0;
    if (datos.tipo === 'mensaje') {
      const { tipo, ...evento } = datos;
      log(`entregado ${evento.eventId} de ${evento.usuario} (recibido en ${evento.instancia}) ` +
          `a ${destinatarios} cliente(s) locales de la sala ${salaId}`);
      io.to(sala(salaId)).emit('mensaje', evento);
    } else if (datos.tipo === 'escribiendo') {
      io.to(sala(salaId)).emit('escribiendo', { salaId, usuario: datos.usuario, activo: true });
    }
  },
  alCambioPresencia: emitirPresencia,
  alDejarDeEscribir(salaId, usuario) {
    if (redis.tieneSala(salaId)) {
      io.to(sala(salaId)).emit('escribiendo', { salaId, usuario, activo: false });
    }
  },
});
iniciarRabbit();

// ── Conexiones de clientes ───────────────────────────────────────────────
io.use((socket, next) => {
  // El nombre de usuario viaja en el handshake: /ws/?usuario=ana
  const usuario = String(socket.handshake.query.usuario ?? socket.handshake.auth?.usuario ?? '').trim();
  if (!NOMBRE_VALIDO.test(usuario)) return next(new Error('usuario inválido en el handshake'));
  socket.data.usuario = usuario;
  socket.data.salas = new Set();
  socket.data.ultimoEscribiendo = new Map();
  next();
});

io.on('connection', (socket) => {
  const usuario = socket.data.usuario;
  log(`${usuario} conectado (socket ${socket.id}); clientes en esta instancia: ${io.engine.clientsCount}`);
  // Importante: los manejadores se registran ANTES de cualquier await; si no,
  // un evento que el cliente mande apenas conecta (p. ej. "unirse") se perdería.
  socket.on('latido', () => redis.latido(usuario).catch((e) => log(`latido: ${e.message}`)));

  socket.on('unirse', async ({ salaId } = {}, ack) => {
    salaId = Number(salaId);
    if (!Number.isInteger(salaId) || salaId <= 0) return responder(ack, { ok: false, error: 'sala inválida' });
    if (!socket.data.salas.has(salaId)) {
      socket.data.salas.add(salaId);
      socket.join(sala(salaId));
      await redis.entrarSala(salaId);
      log(`${usuario} entró a la sala ${salaId}`);
    }
    responder(ack, { ok: true, instancia: config.instancia });
  });

  socket.on('salir', async ({ salaId } = {}, ack) => {
    salaId = Number(salaId);
    if (socket.data.salas.delete(salaId)) {
      socket.leave(sala(salaId));
      await redis.salirSala(salaId);
    }
    responder(ack, { ok: true });
  });

  socket.on('mensaje', async ({ salaId, texto } = {}, ack) => {
    salaId = Number(salaId);
    texto = String(texto ?? '').trim();
    if (!socket.data.salas.has(salaId)) return responder(ack, { ok: false, error: 'no estás en esa sala' });
    if (!texto || texto.length > 1000) return responder(ack, { ok: false, error: 'mensaje vacío o muy largo' });

    const evento = {
      eventId: randomUUID(),
      salaId,
      usuario,
      texto,
      instancia: config.instancia, // instancia que aceptó el mensaje
      fecha: new Date().toISOString(),
    };
    log(`mensaje ${evento.eventId} de ${usuario} en sala ${salaId} → PUBLISH chat:sala:${salaId}`);
    try {
      await redis.publicarEnSala(salaId, { tipo: 'mensaje', ...evento }); // tiempo real (todas las instancias)
    } catch (e) {
      log(`error publicando en Redis: ${e.message}`);
      return responder(ack, { ok: false, error: 'no se pudo enviar' });
    }
    publicarEvento(evento); // historial + webhooks (RabbitMQ)
    responder(ack, { ok: true, eventId: evento.eventId });
  });

  socket.on('escribiendo', async ({ salaId } = {}) => {
    salaId = Number(salaId);
    if (!socket.data.salas.has(salaId)) return;
    // Máximo una escritura por segundo por usuario y sala (el cliente también lo limita).
    const ahora = Date.now();
    if (ahora - (socket.data.ultimoEscribiendo.get(salaId) ?? 0) < 1000) return;
    socket.data.ultimoEscribiendo.set(salaId, ahora);
    try {
      const nueva = await redis.marcarEscribiendo(salaId, usuario);
      if (nueva) await redis.publicarEnSala(salaId, { tipo: 'escribiendo', usuario });
    } catch (e) {
      log(`escribiendo: ${e.message}`);
    }
  });

  socket.on('disconnect', async (motivo) => {
    log(`${usuario} desconectado (${motivo})`);
    for (const salaId of socket.data.salas) await redis.salirSala(salaId).catch(() => {});
    // La presencia NO se borra: expira sola a los 30 s si no llegan más latidos.
  });

  socket.emit('bienvenida', { instancia: config.instancia, usuario });
  redis
    .latido(usuario)
    .then(() => redis.enLinea())
    .then((lista) => socket.emit('presencia', lista))
    .catch((e) => log(`error de presencia: ${e.message}`));
});

function responder(ack, datos) {
  if (typeof ack === 'function') ack(datos);
}

// ── Arranque y apagado ───────────────────────────────────────────────────
servidor.listen(config.puerto, async () => {
  log(`chat-server escuchando en :${config.puerto} (Socket.IO en /ws)`);
  await registrarEnConsul();
});

let apagando = false;
async function apagar(senal) {
  if (apagando) return;
  apagando = true;
  log(`señal ${senal}: apagando`);
  await darDeBajaEnConsul();
  io.close();
  setTimeout(() => process.exit(0), 500);
}
process.on('SIGTERM', () => apagar('SIGTERM'));
process.on('SIGINT', () => apagar('SIGINT'));
