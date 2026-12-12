# Cómo funciona WinBridge, explicado con diagramas

**Lector:** personas
**Última revisión:** 2026-12-11

**En corto:** WinBridge deja que Claude, desde tu Mac, vea y use el escritorio de tu PC con Windows por una red privada,
con una clave que solo tiene tu Mac. Cada sección responde una pregunta, la compara con algo cotidiano, la dibuja y
termina en pasos.

![Vista general: tu Mac pide por una red privada y el PC con Windows solo permite una lista corta de acciones](../diagrams/como-funciona.png)

[Diagrama a pantalla completa](../diagrams/como-funciona.html). Leer y escribir archivos también existe, pero solo si
se activa a propósito (ver [Qué puede hacer](#qué-puede-hacer-9-herramientas-siempre-el-resto-solo-si-lo-activas)).

| Pregunta | Sección |
|---|---|
| ¿Por dónde entra la Mac? | [Dos puertas](#dos-puertas-una-para-arreglar-otra-para-usar) |
| ¿Qué puede hacer Claude en el PC? | [Qué puede hacer](#qué-puede-hacer-9-herramientas-siempre-el-resto-solo-si-lo-activas) |
| ¿Qué lo protege de una mala configuración? | [Modo estricto](#modo-estricto-si-algo-está-mal-configurado-no-arranca) |
| ¿Cómo corre tareas largas? | [Trabajos](#trabajos-tareas-largas-solo-de-un-menú-aprobado) |
| ¿Qué son las recetas? | [Recetas](#recetas-pasos-ya-armados-con-lo-que-hay-hoy-en-el-pc) |
| ¿Cómo se actualiza sin romperlo? | [Versión nueva](#versión-nueva-si-no-arranca-vuelve-sola-a-la-anterior) |

## Dos puertas: una para arreglar, otra para usar

Al PC se entra solo por Tailscale, una red privada cifrada entre tus equipos. Desde Internet o desde el wifi de la casa
no se ve.

> Como un local: la puerta de atrás es para el técnico con su llave; la de adelante, para el cliente con su tarjeta.

![Las piezas de WinBridge y por dónde pasa cada cosa](../diagrams/arquitectura.png)

1. **Puerta de servicio (SSH, puerto 22):** la usa el programa `winbridge` de la Mac para instalar, emparejar, revisar
   la salud (`doctor`) y actualizar. Solo abre con tu llave pública.
2. **Puerta principal (MCP, puerto 8091):** por aquí Claude pide «captura la pantalla» o «haz clic». Cada pedido lleva
   la clave del MCP, guardada en el Llavero de la Mac y en el Credential Manager del PC.
3. Al iniciar sesión en Windows, un supervisor lee la clave y arranca el agente (un programa en Go).

Detalle técnico: [architecture.md](../architecture.md).

## Qué puede hacer: 9 herramientas siempre, el resto solo si lo activas

> Como una persona sentada frente al PC: mira, hace clic y escribe. Nada de abrir una consola por detrás.

| Herramienta | Qué hace | Herramienta | Qué hace |
|---|---|---|---|
| `Snapshot` | ver la pantalla | `Scroll` | desplazar |
| `Click` | hacer clic | `Shortcut` | atajos de teclado |
| `Type` | escribir | `FocusWindow` | traer una ventana |
| `Move` | mover el ratón | `Wait` | esperar |
| `GetSystemInfo` | datos del PC | | |

Extras que se encienden en la configuración (`local.toml`):

| Extra | Qué hace | Se enciende con |
|---|---|---|
| `Diagnose`, `Processes` | salud, registros y lista de programas (solo lectura) | siempre presentes |
| Trabajos (`SubmitJob`…) | tareas aprobadas, ver [Trabajos](#trabajos-tareas-largas-solo-de-un-menú-aprobado) | `[jobs]` |
| Archivos (`ListFiles`, `ReadFile`, `WriteFile`) | leer y escribir solo en carpetas elegidas, nunca ejecutables | `[files]` ([ADR 0003](../adr/0003-herramientas-de-archivos-opt-in.md)) |
| Pasarela (`CallServerTool`…) | otros servidores MCP permitidos | `[servers]` ([GATEWAY.md](../GATEWAY.md)) |

## Modo estricto: si algo está mal configurado, no arranca

> Como el chequeo de un piloto: si una luz no da verde, el avión no despega.

![Las cuatro reglas que el agente revisa al arrancar](../diagrams/modo-estricto.png)

Con `WINBRIDGE_STRICT=1`, el agente revisa 4 reglas antes de abrir la puerta:

1. Usa HTTP en un puerto entre 1024 y 65535.
2. Escucha solo en la dirección de Tailscale.
3. Hay clave y no hay herramientas peligrosas.
4. Ofrece exactamente las 9 herramientas.

Si una falla, se niega a arrancar y dice cuál. Por qué solo nueve y solo Tailscale:
[ADR 0001](../adr/0001-perfil-estricto-solo-tailscale.md).

## Trabajos: tareas largas, solo de un menú aprobado

Hay cosas que no conviene hacer a clics: compilar, medir, correr pruebas.

> Como un restaurante con carta fija: pides un plato del menú; no puedes entrar a la cocina a cocinar lo que quieras.

![Flujo de un trabajo: de la petición al resultado](../diagrams/trabajos.png)

1. Claude pide un trabajo por nombre con `SubmitJob`, por ejemplo `smoke`.
2. El agente deja la petición en la carpeta `inbox`.
3. El ejecutor, con permisos de administrador, la compara con `manifest.json`: firma del guion, formato de cada dato y
   tiempo máximo.
4. Si cuadra, lo corre y escribe resultado y registro en `out`. Claude lo lee con `WaitJob`.

Detalle: [JOBS.md](../JOBS.md).

## Recetas: pasos ya armados con lo que hay hoy en el PC

Una receta es un pedido de un solo comando que el agente convierte en pasos, usando lo que hay ahora en el PC: ventanas
abiertas, trabajos disponibles y carpetas legibles.

> Como una receta de cocina: el agente mira qué hay en la nevera y te da los pasos con esos ingredientes.

![Cómo se resuelve una receta: Claude Code pide, el agente arma los pasos y Claude los sigue](../diagrams/receta.png)

| Receta | Para qué |
|---|---|
| `ui-check` | revisar una ventana, por ejemplo abrir el menú Archivo del Bloc de notas |
| `remote-build` | correr un trabajo y buscar el primer error |
| `log-debug` | leer el registro más reciente y resumir la causa |

En Claude Code se escriben como `/mcp__winbridge__ui-check`. Claude Code separa los datos por espacios, así que un texto
con espacios va entre comillas:

```
/mcp__winbridge__ui-check Bloc "abrir el menu archivo"
```

## Versión nueva: si no arranca, vuelve sola a la anterior

> Como cambiar una bombilla con la vieja en la mano: si la nueva no prende, vuelves a poner la vieja.

![Cómo llega una versión nueva al PC y cómo vuelve atrás si falla](../diagrams/version.png)

1. Pruebas en verde: Python, el agente y el programa de la Mac en Go, y el instalador.
2. Paquete: `winbridge-X.Y.Z-bundle.zip`.
3. `winbridge update` lo copia por la puerta de servicio y lo instala.
4. Si la nueva versión no arranca, se reinstala sola la anterior y la respuesta dice `rolled_back: true`.
5. Se comprueba con `winbridge status` (versión) y `winbridge doctor` (salud).
6. Para publicarla en GitHub se etiqueta `winbridge-vX.Y.Z`; las etiquetas `v*` son del proyecto original
   (`winremote-mcp`). Pasos: [operar-winbridge.md](operar-winbridge.md#publish-a-version).

## Lo que no hace

Sin consola remota, sin escritura del registro, sin control de servicios y sin saltarse el bloqueo de Windows: si la
sesión está bloqueada, las herramientas de escritorio fallan con un mensaje claro.
