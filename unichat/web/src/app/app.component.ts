import { Component, signal } from '@angular/core';
import { LoginComponent } from './login.component';
import { ChatComponent } from './chat.component';

@Component({
  selector: 'app-root',
  standalone: true,
  imports: [LoginComponent, ChatComponent],
  template: `
    @if (usuario(); as u) {
      <app-chat [usuario]="u" (salir)="cerrar()" />
    } @else {
      <app-login (entro)="entrar($event)" />
    }
  `,
})
export class AppComponent {
  // sessionStorage: cada pestaña puede ser un usuario distinto (útil para la demo).
  readonly usuario = signal<string | null>(sessionStorage.getItem('unichat.usuario'));

  entrar(nombre: string) {
    sessionStorage.setItem('unichat.usuario', nombre);
    this.usuario.set(nombre);
  }

  cerrar() {
    sessionStorage.removeItem('unichat.usuario');
    this.usuario.set(null);
  }
}
