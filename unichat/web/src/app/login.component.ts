import { Component, inject, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { HttpErrorResponse } from '@angular/common/http';
import { ApiService } from './api.service';

/** HU-01: registrarse con un nombre de usuario (un duplicado responde 409). */
@Component({
  selector: 'app-login',
  standalone: true,
  imports: [FormsModule],
  templateUrl: './login.component.html',
  styleUrl: './login.component.css',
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
