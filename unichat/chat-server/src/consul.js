// Registro en Consul por su API HTTP (misma idea que comun/consul del gateway Go,
// tomada del ejemplo sd-balanceo). El gateway descubre así las 3 instancias.
import os from 'node:os';
import { config, log } from './config.js';

function ipLocal() {
  if (process.env.ADVERTISE_ADDR) return process.env.ADVERTISE_ADDR;
  for (const lista of Object.values(os.networkInterfaces())) {
    for (const a of lista ?? []) {
      if (a.family === 'IPv4' && !a.internal) return a.address;
    }
  }
  return '127.0.0.1';
}

export async function registrarEnConsul() {
  if (!config.consulAddr) {
    log('CONSUL_ADDR vacío: no se registra en Consul');
    return;
  }
  const ip = ipLocal();
  const cuerpo = {
    ID: config.instancia,
    Name: config.servicio,
    Address: ip,
    Port: config.puerto,
    Tags: ['websocket'],
    Meta: { instancia: config.instancia },
    Check: {
      HTTP: `http://${ip}:${config.puerto}/health`,
      Interval: '2s',
      Timeout: '1s',
      DeregisterCriticalServiceAfter: '1m',
    },
  };
  for (let intento = 1; intento <= 30; intento++) {
    try {
      const r = await fetch(`${config.consulAddr}/v1/agent/service/register`, {
        method: 'PUT',
        body: JSON.stringify(cuerpo),
      });
      if (!r.ok) throw new Error(`Consul respondió ${r.status}`);
      log(`registrado en Consul como ${config.instancia} (${config.servicio}) en ${ip}:${config.puerto}`);
      return;
    } catch (e) {
      log(`Consul no disponible (intento ${intento}/30): ${e.message}`);
      await new Promise((ok) => setTimeout(ok, 1000));
    }
  }
  throw new Error('no se pudo registrar en Consul');
}

export async function darDeBajaEnConsul() {
  if (!config.consulAddr) return;
  try {
    await fetch(`${config.consulAddr}/v1/agent/service/deregister/${encodeURIComponent(config.instancia)}`, {
      method: 'PUT',
    });
    log('dado de baja en Consul');
  } catch (e) {
    log(`no se pudo dar de baja en Consul: ${e.message}`);
  }
}
