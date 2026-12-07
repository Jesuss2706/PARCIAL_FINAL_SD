import { Injectable, inject, signal } from '@angular/core';
import { HttpClient, HttpResponse } from '@angular/common/http';
import { Observable, map, tap } from 'rxjs';
import { PaginaHistorial, Rastro, Sala, Usuario } from './modelos';

/**
 * Cliente REST. Todo pasa por HAProxy → API Gateway (rutas relativas /api/...).
 * Guarda en `rastro` qué réplica (X-Instance) y qué gateway (X-Gateway) respondió.
 */
@Injectable({ providedIn: 'root' })
export class ApiService {
  private http = inject(HttpClient);
  readonly rastro = signal<Rastro | null>(null);

  private seguir<T>(ruta: string) {
    return (obs: Observable<HttpResponse<T>>) =>
      obs.pipe(
        tap((r) =>
          this.rastro.set({ ruta, instancia: r.headers.get('X-Instance'), gateway: r.headers.get('X-Gateway') }),
        ),
        map((r) => r.body as T),
      );
  }

  registrar(nombre: string) {
    return this.http
      .post<Usuario>('/api/usuarios', { nombre }, { observe: 'response' })
      .pipe(this.seguir<Usuario>('POST /api/usuarios'));
  }

  consultarUsuario(nombre: string) {
    return this.http
      .get<Usuario>(`/api/usuarios/${encodeURIComponent(nombre)}`, { observe: 'response' })
      .pipe(this.seguir<Usuario>('GET /api/usuarios/{nombre}'));
  }

  salas(usuario: string) {
    return this.http
      .get<{ salas: Sala[] }>('/api/salas', { params: { usuario }, observe: 'response' })
      .pipe(this.seguir<{ salas: Sala[] }>('GET /api/salas'), map((r) => r.salas));
  }

  crearSala(nombre: string, creador: string, notificar: boolean) {
    return this.http
      .post<Sala>('/api/salas', { nombre, creador, notificar }, { observe: 'response' })
      .pipe(this.seguir<Sala>('POST /api/salas'));
  }

  unirse(salaId: number, usuario: string) {
    return this.http
      .post(`/api/salas/${salaId}/miembros`, { usuario }, { observe: 'response' })
      .pipe(this.seguir('POST /api/salas/{id}/miembros'));
  }

  cambiarNotificacion(salaId: number, notificar: boolean) {
    return this.http
      .patch(`/api/salas/${salaId}/notificaciones`, { notificar }, { observe: 'response' })
      .pipe(this.seguir('PATCH /api/salas/{id}/notificaciones'));
  }

  historial(salaId: number, pagina = 0, tamano = 50) {
    return this.http
      .get<PaginaHistorial>(`/api/historial/salas/${salaId}`, {
        params: { pagina, tamano },
        observe: 'response',
      })
      .pipe(this.seguir<PaginaHistorial>('GET /api/historial/salas/{id}'));
  }
}
