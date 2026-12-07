import { Injectable, NgZone, computed, inject, signal } from '@angular/core';
import { io, Socket } from 'socket.io-client';
import { EnLinea, Mensaje } from './modelos';

/**
 * Conexión en tiempo real con los chat-server (Socket.IO sobre WebSocket).
 *
 *  - La conexión entra por HAProxy → gateway → /ws → alguno de los 3 chat-server.
 *  - El usuario va en el handshake (?usuario=ana).
 *  - Latido cada 10 s → presence:{usuario} con TTL 30 s.
 *  - "Escribiendo": máximo un aviso por segundo → typing:{sala}:{usuario} con TTL 3 s.
 *  - Si el chat-server se cae, Socket.IO reconecta solo (a otra instancia),
 *    se vuelve a unir a las salas y el componente recarga el historial (HU-09).
 */
@Injectable({ providedIn: 'root' })
export class ChatService {
  private zona = inject(NgZone);
  private socket: Socket | null = null;
  private latidoTimer: ReturnType<typeof setInterval> | null = null;
  private ultimoEscribiendo = new Map<number, number>();
  private temporizadores = new Map<string, ReturnType<typeof setTimeout>>();
  private salasUnidas = new Set<number>();

  readonly conectado = signal(false);
  readonly instancia = signal<string | null>(null);
  readonly enLinea = signal<EnLinea[]>([]);
  /** Mensajes por sala, ordenados por fecha y sin duplicados (por eventId). */
  readonly mensajes = signal<Record<number, Mensaje[]>>({});
  /** salaId → usuarios escribiendo */
  readonly escribiendo = signal<Record<number, string[]>>({});
  /** Aumenta en cada reconexión: el componente lo usa para recargar el historial. */
  readonly reconexiones = signal(0);
  readonly totalEnLinea = computed(() => this.enLinea().length);

  conectar(usuario: string) {
    if (this.socket) return;
    let primera = true;
    this.socket = io(window.location.origin, {
      path: '/ws',
      transports: ['websocket'], // sin long-polling: no hacen falta sesiones pegajosas
      query: { usuario },
      reconnectionDelay: 1000,
      reconnectionDelayMax: 3000,
    });

    const s = this.socket;
    const enZona = (fn: (...a: any[]) => void) => (...a: any[]) => this.zona.run(() => fn(...a));

    s.on('connect', enZona(() => {
      this.conectado.set(true);
      for (const salaId of this.salasUnidas) s.emit('unirse', { salaId });
      if (!primera) this.reconexiones.update((n) => n + 1);
      primera = false;
      this.iniciarLatido();
    }));
    s.on('disconnect', enZona(() => {
      this.conectado.set(false);
      this.instancia.set(null);
      this.detenerLatido();
    }));
    s.on('bienvenida', enZona((d: { instancia: string }) => this.instancia.set(d.instancia)));
    s.on('presencia', enZona((lista: EnLinea[]) => this.enLinea.set(lista)));
    s.on('mensaje', enZona((m: Mensaje) => this.agregar(m.salaId, [m])));
    s.on('escribiendo', enZona((d: { salaId: number; usuario: string; activo: boolean }) => {
      if (d.usuario === usuario) return;
      this.marcarEscribiendo(d.salaId, d.usuario, d.activo);
    }));
  }

  desconectar() {
    this.detenerLatido();
    this.socket?.disconnect();
    this.socket = null;
    this.salasUnidas.clear();
    this.mensajes.set({});
  }

  unirse(salaId: number) {
    this.salasUnidas.add(salaId);
    this.socket?.emit('unirse', { salaId });
  }

  enviar(salaId: number, texto: string): Promise<{ ok: boolean; error?: string }> {
    return new Promise((ok) => {
      if (!this.socket?.connected) return ok({ ok: false, error: 'sin conexión, reconectando…' });
      this.socket.timeout(5000).emit('mensaje', { salaId, texto }, (err: unknown, r: { ok: boolean; error?: string }) =>
        this.zona.run(() => ok(err ? { ok: false, error: 'el servidor no respondió' } : r)),
      );
    });
  }

  /** Se llama en cada pulsación; solo emite como máximo una vez por segundo. */
  tecleando(salaId: number) {
    const ahora = Date.now();
    if (ahora - (this.ultimoEscribiendo.get(salaId) ?? 0) < 1000) return;
    this.ultimoEscribiendo.set(salaId, ahora);
    this.socket?.emit('escribiendo', { salaId });
  }

  /** Mezcla mensajes (del historial o en vivo) evitando duplicados por eventId. */
  agregar(salaId: number, nuevos: Mensaje[]) {
    this.mensajes.update((todo) => {
      const porId = new Map((todo[salaId] ?? []).map((m) => [m.eventId, m]));
      for (const m of nuevos) porId.set(m.eventId, m);
      const lista = [...porId.values()].sort((a, b) => a.fecha.localeCompare(b.fecha));
      return { ...todo, [salaId]: lista };
    });
  }

  private marcarEscribiendo(salaId: number, usuario: string, activo: boolean) {
    const clave = `${salaId}:${usuario}`;
    clearTimeout(this.temporizadores.get(clave));
    this.temporizadores.delete(clave);
    this.escribiendo.update((todo) => {
      const set = new Set(todo[salaId] ?? []);
      activo ? set.add(usuario) : set.delete(usuario);
      return { ...todo, [salaId]: [...set] };
    });
    if (activo) {
      // Respaldo local: si por algún motivo no llega el aviso de expiración,
      // se oculta igual a los 3,5 s (la clave en Redis dura 3 s).
      this.temporizadores.set(
        clave,
        setTimeout(() => this.zona.run(() => this.marcarEscribiendo(salaId, usuario, false)), 3500),
      );
    }
  }

  private iniciarLatido() {
    this.detenerLatido();
    this.socket?.emit('latido');
    this.latidoTimer = setInterval(() => this.socket?.emit('latido'), 10_000);
  }

  private detenerLatido() {
    if (this.latidoTimer) clearInterval(this.latidoTimer);
    this.latidoTimer = null;
  }
}
