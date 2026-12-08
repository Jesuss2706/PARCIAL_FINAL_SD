import {
  Component, ElementRef, OnDestroy, OnInit, computed, effect, inject, input, output, signal, viewChild,
} from '@angular/core';
import { DatePipe } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { HttpErrorResponse } from '@angular/common/http';
import { ApiService } from './api.service';
import { ChatService } from './chat.service';
import { Sala } from './modelos';

@Component({
  selector: 'app-chat',
  standalone: true,
  imports: [FormsModule, DatePipe],
  templateUrl: './chat.component.html',
  styleUrl: './chat.component.css',
})
export class ChatComponent implements OnInit, OnDestroy {
  readonly usuario = input.required<string>();
  readonly salir = output<void>();

  readonly api = inject(ApiService);
  readonly chat = inject(ChatService);

  readonly salas = signal<Sala[]>([]);
  readonly salasDesplegadas = signal(false);
  readonly salaActivaId = signal<number | null>(null);
  readonly salaActiva = computed(() => this.salas().find((s) => s.id === this.salaActivaId()) ?? null);
  readonly misSalas = computed(() => this.salas().filter((s) => s.esMiembro));
  readonly otrasSalas = computed(() => this.salas().filter((s) => !s.esMiembro));
  readonly mensajes = computed(() => {
    const id = this.salaActivaId();
    return id ? this.chat.mensajes()[id] ?? [] : [];
  });
  readonly escribiendo = computed(() => {
    const id = this.salaActivaId();
    return id ? this.chat.escribiendo()[id] ?? [] : [];
  });

  /** Paginación del historial por sala: próxima página a pedir y si quedan más. */
  private paginas = new Map<number, { siguiente: number; hayMas: boolean }>();
  readonly hayMasHistorial = signal(false);
  readonly cargandoHistorial = signal(false);

  nuevaSala = '';
  nuevaSalaNotificar = false;
  texto = '';
  readonly aviso = signal('');

  private lista = viewChild<ElementRef<HTMLElement>>('lista');
  private sondeo: ReturnType<typeof setInterval> | null = null;
  private pegadoAbajo = true;

  constructor() {
    // Al reconectar (p. ej. se cayó un chat-server) se recarga el historial
    // de la sala abierta para no perder mensajes de la conversación (HU-09).
    effect(() => {
      if (this.chat.reconexiones() > 0) {
        const id = this.salaActivaId();
        if (id) this.cargarHistorial(id, true);
      }
    });
    // Baja automáticamente al llegar mensajes si el usuario estaba al final.
    effect(() => {
      this.mensajes();
      queueMicrotask(() => this.bajar());
    });
  }

  ngOnInit() {
    this.chat.conectar(this.usuario());
    this.recargarSalas(true);
    // HU-02: la lista de salas se refresca sola para ver las que crean otros.
    this.sondeo = setInterval(() => this.recargarSalas(), 4000);
  }

  ngOnDestroy() {
    if (this.sondeo) clearInterval(this.sondeo);
  }

  recargarSalas(primera = false) {
    this.api.salas(this.usuario()).subscribe({
      next: (salas) => {
        this.salas.set(salas);
        for (const s of salas) if (s.esMiembro) this.chat.unirse(s.id);
        if (primera && !this.salaActivaId() && this.misSalas().length) this.abrir(this.misSalas()[0]);
      },
      error: () => this.mostrarAviso('No se pudo cargar la lista de salas'),
    });
  }

  crearSala() {
    const nombre = this.nuevaSala.trim();
    if (!nombre) return;
    this.api.crearSala(nombre, this.usuario(), this.nuevaSalaNotificar).subscribe({
      next: (s) => {
        this.nuevaSala = '';
        this.nuevaSalaNotificar = false;
        this.salas.update((l) => [...l, s]);
        this.chat.unirse(s.id);
        this.abrir(s);
      },
      error: (e: HttpErrorResponse) => this.mostrarAviso(e.error?.error ?? 'No se pudo crear la sala'),
    });
  }

  unirse(s: Sala) {
    this.api.unirse(s.id, this.usuario()).subscribe({
      next: () => {
        this.salas.update((l) => l.map((x) => (x.id === s.id ? { ...x, esMiembro: true, miembros: x.miembros + 1 } : x)));
        this.chat.unirse(s.id);
        this.abrir({ ...s, esMiembro: true });
      },
      error: () => this.mostrarAviso('No se pudo unir a la sala'),
    });
  }

  abrir(s: Sala) {
    if (!s.esMiembro) return;
    this.salasDesplegadas.set(false);
    this.salaActivaId.set(s.id);
    this.pegadoAbajo = true;
    this.cargarHistorial(s.id, true);
  }

  /** HU-06: al entrar a la sala se ven los últimos 50 mensajes; "anteriores" pide la siguiente página. */
  cargarHistorial(salaId: number, desdeCero: boolean) {
    const estado = this.paginas.get(salaId);
    const pagina = desdeCero || !estado ? 0 : estado.siguiente;
    this.cargandoHistorial.set(true);
    this.api.historial(salaId, pagina, 50).subscribe({
      next: (p) => {
        this.chat.agregar(salaId, p.mensajes);
        const anterior = this.paginas.get(salaId);
        const siguiente = desdeCero && anterior ? Math.max(anterior.siguiente, 1) : pagina + 1;
        this.paginas.set(salaId, { siguiente, hayMas: desdeCero && anterior ? anterior.hayMas : p.hayMas });
        if (this.salaActivaId() === salaId) this.hayMasHistorial.set(this.paginas.get(salaId)!.hayMas);
        this.cargandoHistorial.set(false);
      },
      error: () => {
        this.cargandoHistorial.set(false);
        this.mostrarAviso('No se pudo cargar el historial');
      },
    });
  }

  anteriores() {
    const id = this.salaActivaId();
    if (!id) return;
    this.pegadoAbajo = false;
    this.cargarHistorial(id, false);
  }

  cambiarNotificacion(s: Sala) {
    const valor = !s.notificar;
    this.api.cambiarNotificacion(s.id, valor).subscribe({
      next: () => this.salas.update((l) => l.map((x) => (x.id === s.id ? { ...x, notificar: valor } : x))),
      error: () => this.mostrarAviso('No se pudo cambiar la notificación'),
    });
  }

  async enviar() {
    const id = this.salaActivaId();
    const texto = this.texto.trim();
    if (!id || !texto) return;
    this.texto = '';
    this.pegadoAbajo = true;
    const r = await this.chat.enviar(id, texto);
    if (!r.ok) {
      this.texto = texto;
      this.mostrarAviso(r.error ?? 'No se pudo enviar');
    }
  }

  tecleando() {
    const id = this.salaActivaId();
    if (id) this.chat.tecleando(id);
  }

  alDesplazar(el: HTMLElement) {
    this.pegadoAbajo = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
  }

  textoEscribiendo(lista: string[]) {
    if (lista.length === 1) return `${lista[0]} está escribiendo…`;
    if (lista.length === 2) return `${lista[0]} y ${lista[1]} están escribiendo…`;
    return `${lista.length} personas están escribiendo…`;
  }

  inicial(nombre: string) {
    return nombre.charAt(0).toUpperCase();
  }

  colorDe(nombre: string) {
    let h = 0;
    for (const c of nombre) h = (h * 31 + c.charCodeAt(0)) % 360;
    return `hsl(${h} 45% 32%)`;
  }

  cerrarSesion() {
    this.chat.desconectar();
    this.salir.emit();
  }

  private bajar() {
    const el = this.lista()?.nativeElement;
    if (el && this.pegadoAbajo) el.scrollTop = el.scrollHeight;
  }

  private mostrarAviso(t: string) {
    this.aviso.set(t);
    setTimeout(() => this.aviso() === t && this.aviso.set(''), 4000);
  }
}
