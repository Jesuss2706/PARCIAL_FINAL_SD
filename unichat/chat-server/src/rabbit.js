// Publicador de eventos en RabbitMQ (exchange chat.events, tipo fanout).
// Idea tomada de PublicadorRabbit del ejemplo de chat grupal: se publica SOLO
// en la instancia que recibió el mensaje, así cada mensaje se encola una vez.
//
// Mejoras: canal con confirmaciones (publisher confirms) y una cola local de
// pendientes: si RabbitMQ está caído, los eventos se guardan en memoria y se
// publican al reconectar (el chat en tiempo real sigue funcionando por Redis).
import amqp from 'amqplib';
import { config, log } from './config.js';

let canal = null;
const pendientes = [];

export function iniciarRabbit() {
  conectar();
}

async function conectar() {
  try {
    const conn = await amqp.connect(config.rabbitUrl);
    conn.on('error', (e) => log(`[rabbit] error de conexión: ${e.message}`));
    conn.on('close', () => {
      canal = null;
      log('[rabbit] conexión cerrada; reconectando en 3 s');
      setTimeout(conectar, 3000);
    });
    const ch = await conn.createConfirmChannel();
    ch.on('error', (e) => log(`[rabbit] error de canal: ${e.message}`));
    // El exchange y las colas los crea RabbitMQ al arrancar (definitions.json).
    await ch.checkExchange(config.exchange);
    canal = ch;
    log(`[rabbit] conectado; publicando en el exchange ${config.exchange}`);
    vaciarPendientes();
  } catch (e) {
    canal = null;
    log(`[rabbit] no disponible (${e.message}); reintento en 3 s`);
    setTimeout(conectar, 3000);
  }
}

function enviar(evento) {
  return new Promise((resolver, rechazar) => {
    if (!canal) return rechazar(new Error('sin conexión a RabbitMQ'));
    canal.publish(
      config.exchange,
      '', // fanout: la routing key se ignora
      Buffer.from(JSON.stringify(evento)),
      { persistent: true, contentType: 'application/json', messageId: evento.eventId, type: 'mensaje' },
      (err) => (err ? rechazar(err) : resolver()),
    );
  });
}

export async function publicarEvento(evento) {
  try {
    await enviar(evento);
    log(`[rabbit] evento ${evento.eventId} publicado en ${config.exchange}`);
  } catch (e) {
    pendientes.push(evento);
    log(`[rabbit] no se pudo publicar ${evento.eventId} (${e.message}); queda pendiente (${pendientes.length})`);
  }
}

async function vaciarPendientes() {
  while (pendientes.length && canal) {
    const evento = pendientes[0];
    try {
      await enviar(evento);
      pendientes.shift();
      log(`[rabbit] pendiente ${evento.eventId} publicado`);
    } catch {
      return;
    }
  }
}
