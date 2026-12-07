import { Component, inject, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { HttpErrorResponse } from '@angular/common/http';
import { ApiService } from './api.service';

/** HU-01: registrarse con un nombre de usuario (un duplicado responde 409). */
@Component({
  selector: 'app-login',
  standalone: true,
  imports: [FormsModule],
  template: `
    <div class="login">
      <div class="tarjeta">
        <div class="marca">Uni<span>Chat</span></div>
        <p class="sub">Chat distribuido por salas para grupos de estudio</p>

        <form (ngSubmit)="registrar()">
          <label for="nombre">Nombre de usuario</label>
          <input id="nombre" name="nombre" [(ngModel)]="nombre" autocomplete="off" maxlength="20"
                 placeholder="ej. ana_g" autofocus />
          <button class="primario" type="submit" [disabled]="cargando()">Registrarme</button>
          <button class="secundario" type="button" (click)="entrar()" [disabled]="cargando()">
            Ya tengo usuario, entrar
          </button>
        </form>

        @if (error()) {
          <div class="error">
            {{ error() }}
            @if (duplicado()) {
              <button class="enlace" (click)="entrar()">Entrar como {{ nombre.trim() }}</button>
            }
          </div>
        }
        <p class="nota">De 3 a 20 letras, números o guion bajo.</p>
      </div>
    </div>
  `,
  styles: [`
    .login { min-height: 100vh; display: grid; place-items: center; padding: 24px; }
    .tarjeta { width: 100%; max-width: 380px; background: var(--panel); border: 1px solid var(--borde);
      border-radius: 16px; padding: 32px; box-shadow: 0 10px 30px rgba(20, 30, 60, .08); }
    .marca { font-size: 30px; font-weight: 800; letter-spacing: -.5px; }
    .marca span { color: var(--acento); }
    .sub { color: var(--tenue); margin: 4px 0 24px; }
    form { display: flex; flex-direction: column; gap: 10px; }
    label { font-size: 13px; font-weight: 600; color: var(--tenue); }
    .error { margin-top: 14px; padding: 10px 12px; border-radius: 8px; background: #fdecec; color: #a12020;
      font-size: 14px; display: flex; flex-direction: column; gap: 6px; align-items: flex-start; }
    .nota { color: var(--tenue); font-size: 12px; margin: 14px 0 0; }
  `],
})
export class LoginComponent {
  private api = inject(ApiService);
  readonly entro = output<string>();
  nombre = '';
  readonly error = signal('');
  readonly duplicado = signal(false);
  readonly cargando = signal(false);

  registrar() {
    const nombre = this.nombre.trim();
    if (!nombre) return;
    this.cargando.set(true);
    this.error.set('');
    this.duplicado.set(false);
    this.api.registrar(nombre).subscribe({
      next: (u) => this.entro.emit(u.nombre),
      error: (e: HttpErrorResponse) => {
        this.cargando.set(false);
        if (e.status === 409) {
          this.duplicado.set(true);
          this.error.set(`409 · El nombre "${nombre}" ya está registrado.`);
        } else {
          this.error.set(e.error?.error ?? `Error ${e.status}: no se pudo registrar`);
        }
      },
    });
  }

  entrar() {
    const nombre = this.nombre.trim();
    if (!nombre) return;
    this.cargando.set(true);
    this.error.set('');
    this.api.consultarUsuario(nombre).subscribe({
      next: (u) => this.entro.emit(u.nombre),
      error: (e: HttpErrorResponse) => {
        this.cargando.set(false);
        this.duplicado.set(false);
        this.error.set(e.status === 404 ? `El usuario "${nombre}" no existe. Regístrate primero.` : `Error ${e.status}`);
      },
    });
  }
}
