// worker-notificaciones: consume q.notificaciones y envía dos webhooks HTTP POST
// por cada mensaje:
//   1. Bot API de Telegram (sendMessage), solo si la sala tiene la notificación activa
//   2. Sistema externo (POST /webhook), siempre
//
// Basado en workertelegram del ejemplo de chat grupal (ConsumidorMensajes y
// ClienteTelegram: clasificación de errores, backoff exponencial y retry_after).
// Cambios: ACK MANUAL, segundo webhook, y DLQ real (q.notificaciones.dlq).
//
//   éxito en ambos destinos            → ack (sale de la cola)
//   error temporal (red, 5xx, 429)     → reintento con espera creciente: 1, 2, 4, 8 s
//   reintentos agotados / error 4xx    → nack sin reencolar → chat.events.dlx → q.notificaciones.dlq
//   mensaje ilegible                   → directo a la DLQ
//
// Si el worker está detenido, los mensajes se acumulan en la cola (durable) y
// se procesan al volver.
import amqp from 'amqplib';
import os from 'node:os';

const cfg = {
  instancia: process.env.INSTANCIA || os.hostname(),
  rabbitUrl: process.env.RABBITMQ_URL || 'amqp://unichat:unichat123@localhost:5672',
  cola: process.env.COLA_NOTIFICACIONES || 'q.notificaciones',
  salasUrl: process.env.MS_SALAS_URL || 'http://localhost:8082',
  externoUrl: process.env.SISTEMA_EXTERNO_URL || 'http://localhost:8090/webhook',
  telegramApi: process.env.TELEGRAM_API_URL || 'https://api.telegram.org',
  telegramToken: (process.env.TELEGRAM_TOKEN || '').trim(),
  telegramChatId: (process.env.TELEGRAM_CHAT_ID || '').trim(),
  maxIntentos: Number(process.env.MAX_INTENTOS || 5),
  esperaInicialMs: Number(process.env.ESPERA_INICIAL_MS || 1000),
};
const log = (...a) => console.log(`[${cfg.instancia}]`, ...a);
const dormir = (ms) => new Promise((ok) => setTimeout(ok, ms));

class ErrorTemporal extends Error {
  constructor(msg, esperaMs = null) {
    super(msg);
    this.esperaMs = esperaMs;
  }
}
class ErrorPermanente extends Error {}

// ── Datos de la sala (nombre y bandera "notificar"), con caché de 10 s ───
const cacheSalas = new Map();
async function obtenerSala(salaId) {
  const enCache = cacheSalas.get(salaId);
  if (enCache && Date.now() - enCache.en < 10_000) return enCache.sala;
  let r;
  try {
    r = await fetch(`${cfg.salasUrl}/salas/${salaId}`, { signal: AbortSignal.timeout(5000) });
  } catch (e) {
    throw new ErrorTemporal(`ms-salas no responde: ${e.message}`);
  }
  if (r.status === 404) throw new ErrorPermanente(`la sala ${salaId} no existe`);
  if (!r.ok) throw new ErrorTemporal(`ms-salas respondió ${r.status}`);
  const sala = await r.json();
  cacheSalas.set(salaId, { sala, en: Date.now() });
  return sala;
}

// ── Destino 1: Telegram ──────────────────────────────────────────────────
async function enviarTelegram(evento, sala) {
  let texto = `💬 [${sala.nombre}] ${evento.usuario}: ${evento.texto}\n(vía ${evento.instancia})`;
  if (texto.length > 4096) texto = texto.slice(0, 4095) + '…'; // límite de Telegram
  let r;
  try {
    r = await fetch(`${cfg.telegramApi}/bot${cfg.telegramToken}/sendMessage`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ chat_id: cfg.telegramChatId, text: texto }),
      signal: AbortSignal.timeout(10_000),
    });
  } catch (e) {
    throw new ErrorTemporal(`Telegram: error de red (${e.message})`);
  }
  const json = await r.json().catch(() => ({}));
  if (r.ok && json.ok) return `message_id ${json.result?.message_id}`;
  const desc = json.description || `HTTP ${r.status}`;
  if (r.status === 429) throw new ErrorTemporal(`Telegram 429: ${desc}`, (json.parameters?.retry_after ?? 1) * 1000);
  if (r.status >= 500) throw new ErrorTemporal(`Telegram ${r.status}: ${desc}`);
  throw new ErrorPermanente(`Telegram ${r.status}: ${desc}`); // token o chat_id malos, bot expulsado...
}

// ── Destino 2: sistema externo ───────────────────────────────────────────
async function enviarExterno(evento, sala) {
  let r;
  try {
    r = await fetch(cfg.externoUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Event-Id': evento.eventId },
      body: JSON.stringify({ ...evento, salaNombre: sala.nombre }),
      signal: AbortSignal.timeout(5000),
    });
  } catch (e) {
    throw new ErrorTemporal(`sistema externo: error de red (${e.message})`);
  }
  if (r.status === 200 || r.status === 201) {
    const json = await r.json().catch(() => ({}));
    return json.duplicado ? 'duplicado (ya lo tenía)' : 'guardado';
  }
  if (r.status === 429 || r.status >= 500) throw new ErrorTemporal(`sistema externo respondió ${r.status}`);
  throw new ErrorPermanente(`sistema externo respondió ${r.status}`);
}

// ── Reintentos con espera creciente ──────────────────────────────────────
async function conReintentos(nombre, eventId, fn) {
  for (let intento = 1; ; intento++) {
    try {
      const resultado = await fn();
      log(`${nombre} ✓ ${eventId}: ${resultado} (intento ${intento})`);
      return;
    } catch (e) {
      if (e instanceof ErrorPermanente) throw e;
      if (intento >= cfg.maxIntentos) throw new ErrorPermanente(`${e.message}; ${cfg.maxIntentos} intentos agotados`);
      const espera = e.esperaMs ?? cfg.esperaInicialMs * 2 ** (intento - 1);
      log(`${nombre} ✗ ${eventId}: ${e.message} → reintento ${intento + 1}/${cfg.maxIntentos} en ${espera} ms`);
      await dormir(espera);
    }
  }
}

async function procesar(evento) {
  let sala;
  await conReintentos('ms-salas', evento.eventId, async () => {
    sala = await obtenerSala(evento.salaId);
    return `sala "${sala.nombre}" notificar=${sala.notificar}`;
  });

  // Cada destino se reintenta por separado: si Telegram ya salió bien y el
  // sistema externo falla, el reintento no vuelve a mandar a Telegram.
  if (!sala.notificar) {
    log(`telegram – ${evento.eventId}: la sala "${sala.nombre}" no tiene notificación activa`);
  } else if (!cfg.telegramToken || !cfg.telegramChatId) {
    log(`telegram – ${evento.eventId}: falta TELEGRAM_TOKEN o TELEGRAM_CHAT_ID en .env, se omite`);
  } else {
    await conReintentos('telegram', evento.eventId, () => enviarTelegram(evento, sala));
  }
  await conReintentos('externo', evento.eventId, () => enviarExterno(evento, sala));
}

// ── Consumo de la cola ───────────────────────────────────────────────────
async function iniciar() {
  try {
    const conn = await amqp.connect(cfg.rabbitUrl);
    conn.on('error', (e) => log(`[rabbit] ${e.message}`));
    conn.on('close', () => {
      log('[rabbit] conexión cerrada; reconectando en 3 s');
      setTimeout(iniciar, 3000);
    });
    const ch = await conn.createChannel();
    await ch.prefetch(1); // uno a la vez: respeta el orden y los límites de Telegram
    await ch.consume(
      cfg.cola,
      async (msg) => {
        if (!msg) return;
        let evento;
        try {
          evento = JSON.parse(msg.content.toString());
          if (!evento.eventId || !evento.salaId) throw new Error('faltan eventId o salaId');
        } catch (e) {
          log(`mensaje ilegible (${e.message}) → DLQ`);
          return ch.nack(msg, false, false);
        }
        log(`recibido ${evento.eventId}: [sala ${evento.salaId}] ${evento.usuario}: ${evento.texto}`);
        try {
          await procesar(evento);
          ch.ack(msg); // ACK manual: solo cuando ambos webhooks terminaron bien
        } catch (e) {
          log(`✗ ${evento.eventId} → DLQ (q.notificaciones.dlq): ${e.message}`);
          ch.nack(msg, false, false); // sin reencolar → dead letter exchange → DLQ
        }
      },
      { noAck: false },
    );
    log(`[rabbit] consumiendo ${cfg.cola} (ack manual, prefetch 1)`);
    log(`telegram ${cfg.telegramToken ? 'configurado' : 'SIN configurar'}; sistema externo en ${cfg.externoUrl}`);
  } catch (e) {
    log(`[rabbit] no disponible (${e.message}); reintento en 3 s`);
    setTimeout(iniciar, 3000);
  }
}

iniciar();
process.on('SIGTERM', () => process.exit(0));
process.on('SIGINT', () => process.exit(0));
