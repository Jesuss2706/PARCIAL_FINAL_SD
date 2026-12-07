// Todo lo que el chat-server hace con Redis:
//   - pub/sub por sala: chat:sala:{id}. Cada instancia se suscribe SOLO a las
//     salas donde tiene clientes conectados (con un contador por sala).
//   - presencia: presence:{usuario} = id de la instancia, TTL 30 s.
//   - escribiendo: typing:{sala}:{usuario}, TTL 3 s.
//   - claves expiradas: Redis avisa por __keyevent@0__:expired y cada instancia
//     actualiza a sus propios clientes (en línea / escribiendo).
//
// Idea base tomada del ejemplo de chat grupal (PublicadorRedis, SuscriptorRedis
// y ServicioEscribiendo), extendida a salas y presencia.
import Redis from 'ioredis';
import { config, claves, log } from './config.js';

export const pub = new Redis(config.redisUrl, { maxRetriesPerRequest: null });
const sub = new Redis(config.redisUrl, { maxRetriesPerRequest: null });

pub.on('error', (e) => log(`[redis] ${e.message}`));
sub.on('error', (e) => log(`[redis-sub] ${e.message}`));

const suscripciones = new Map(); // salaId → cantidad de sockets locales en la sala
let manejadores = null;

/**
 * h.alMensajeSala(salaId, datos)  datos publicados en chat:sala:{id}
 * h.alCambioPresencia()           alguien entró o su presencia expiró
 * h.alDejarDeEscribir(salaId, u)  expiró typing:{sala}:{usuario}
 */
export async function iniciarRedis(h) {
  manejadores = h;
  sub.on('message', (canal, texto) => {
    if (canal === claves.canalPresencia) return manejadores.alCambioPresencia();
    const salaId = Number(canal.slice('chat:sala:'.length));
    try {
      manejadores.alMensajeSala(salaId, JSON.parse(texto));
    } catch (e) {
      log(`[redis] mensaje inválido en ${canal}: ${e.message}`);
    }
  });
  sub.on('pmessage', (_patron, _canal, clave) => {
    if (clave.startsWith('presence:')) {
      log(`[redis] expiró ${clave} → ${clave.slice(9)} queda fuera de línea`);
      manejadores.alCambioPresencia();
    } else if (clave.startsWith('typing:')) {
      const [, salaId, usuario] = clave.split(':');
      manejadores.alDejarDeEscribir(Number(salaId), usuario);
    }
  });
  // Si Redis se reinicia, ioredis reconecta y vuelve a suscribir solo.
  await sub.subscribe(claves.canalPresencia);
  await sub.psubscribe(claves.canalExpiradas);
  log(`[redis] conectado a ${config.redisUrl}; escuchando ${claves.canalPresencia} y claves expiradas`);
}

// ── Pub/sub por sala ─────────────────────────────────────────────────────

export async function entrarSala(salaId) {
  const n = (suscripciones.get(salaId) ?? 0) + 1;
  suscripciones.set(salaId, n);
  if (n === 1) {
    await sub.subscribe(claves.canalSala(salaId));
    log(`[redis] SUBSCRIBE ${claves.canalSala(salaId)} (primer cliente local en la sala)`);
  }
}

export async function salirSala(salaId) {
  const n = (suscripciones.get(salaId) ?? 0) - 1;
  if (n > 0) return suscripciones.set(salaId, n);
  suscripciones.delete(salaId);
  await sub.unsubscribe(claves.canalSala(salaId));
  log(`[redis] UNSUBSCRIBE ${claves.canalSala(salaId)} (no quedan clientes locales)`);
}

export const tieneSala = (salaId) => suscripciones.has(salaId);

export function publicarEnSala(salaId, datos) {
  return pub.publish(claves.canalSala(salaId), JSON.stringify(datos));
}

// ── Presencia ────────────────────────────────────────────────────────────

/** Heartbeat: SET presence:{usuario} {instancia} EX 30. Avisa si es nuevo. */
export async function latido(usuario) {
  const anterior = await pub.set(claves.presencia(usuario), config.instancia, 'EX', config.presenciaTtl, 'GET');
  if (anterior !== config.instancia) {
    // Entró (anterior = null) o se reconectó a otra instancia.
    await pub.publish(claves.canalPresencia, JSON.stringify({ usuario, instancia: config.instancia }));
  }
}

/** Usuarios en línea = claves presence:* vivas (SCAN, no KEYS, para no bloquear Redis). */
export async function enLinea() {
  const encontradas = [];
  let cursor = '0';
  do {
    const [siguiente, lote] = await pub.scan(cursor, 'MATCH', 'presence:*', 'COUNT', 200);
    cursor = siguiente;
    encontradas.push(...lote);
  } while (cursor !== '0');
  if (!encontradas.length) return [];
  const instancias = await pub.mget(encontradas);
  return encontradas
    .map((k, i) => ({ usuario: k.slice('presence:'.length), instancia: instancias[i] }))
    .filter((u) => u.instancia)
    .sort((a, b) => a.usuario.localeCompare(b.usuario));
}

// ── Escribiendo ──────────────────────────────────────────────────────────

/** SET typing:{sala}:{usuario} 1 EX 3. Devuelve true si la clave es nueva. */
export async function marcarEscribiendo(salaId, usuario) {
  const r = await pub.set(claves.escribiendo(salaId, usuario), '1', 'EX', config.escribiendoTtl, 'GET');
  return r === null;
}
