export interface Usuario {
  nombre: string;
  creadoEn: string;
  instancia: string;
}

export interface Sala {
  id: number;
  nombre: string;
  creador: string;
  notificar: boolean;
  creadaEn: string;
  miembros: number;
  esMiembro: boolean;
}

/** Evento de mensaje: lo crea el chat-server y llega por Socket.IO o desde ms-historial. */
export interface Mensaje {
  eventId: string;
  salaId: number;
  usuario: string;
  texto: string;
  instancia: string;
  fecha: string;
}

export interface PaginaHistorial {
  salaId: number;
  pagina: number;
  tamano: number;
  total: number;
  hayMas: boolean;
  mensajes: Mensaje[];
}

export interface EnLinea {
  usuario: string;
  instancia: string;
}

/** Qué réplica y qué gateway respondieron la última petición REST (para la demo). */
export interface Rastro {
  ruta: string;
  instancia: string | null;
  gateway: string | null;
}
