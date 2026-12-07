// Configuración por variables de entorno (todas tienen valor por defecto para correr local).
import os from 'node:os';

export const config = {
  instancia: process.env.INSTANCIA || os.hostname(),
  puerto: Number(process.env.PORT || 8080),
  redisUrl: process.env.REDIS_URL || 'redis://localhost:6379',
  rabbitUrl: process.env.RABBITMQ_URL || 'amqp://unichat:unichat123@localhost:5672',
  exchange: process.env.RABBIT_EXCHANGE || 'chat.events',
  consulAddr: process.env.CONSUL_ADDR || '', // vacío = no se registra (útil en local)
  servicio: process.env.SERVICE_NAME || 'chat-server',
  presenciaTtl: Number(process.env.PRESENCIA_TTL || 30), // s, presence:{usuario}
  escribiendoTtl: Number(process.env.ESCRIBIENDO_TTL || 3), // s, typing:{sala}:{usuario}
};

// Nombres de canales y claves de Redis (un solo lugar para todos).
export const claves = {
  canalSala: (salaId) => `chat:sala:${salaId}`,
  canalPresencia: 'chat:presencia',
  presencia: (usuario) => `presence:${usuario}`,
  escribiendo: (salaId, usuario) => `typing:${salaId}:${usuario}`,
  // Redis avisa aquí cuando una clave con TTL expira (notify-keyspace-events Ex).
  canalExpiradas: '__keyevent@0__:expired',
};

export const log = (...args) => console.log(`[${config.instancia}]`, ...args);
