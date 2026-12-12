# 0005. Recetas (prompts) y recursos MCP de solo lectura

**Lector:** personas
**Estado:** Aceptada (enmienda el ADR 0001 solo en lo que dice aquí)
**Fecha:** 2026-12-11

## Contexto

El [ADR 0001](0001-perfil-estricto-solo-tailscale.md) fija nueve herramientas de escritorio, y los ADR 0002 y 0003 añaden
trabajos y archivos opcionales. Al usar WinBridge desde distintos clientes MCP, el cliente repite las mismas secuencias
(enfocar ventana, capturar, actuar con `waitMs` y `snapshot: true`; lanzar un trabajo y leer su log; inspeccionar un log con
`ReadFile` y `tail_bytes`) y a menudo no conoce qué trabajos, aplicaciones o carpetas tiene configurados el host hasta
consultar varias herramientas.

Ejemplo: pedir una compilación remota sin saber los nombres de los trabajos del manifiesto obliga a llamar primero a
`ListJobs`, explicar el flujo `SubmitJob` → `WaitJob` → `JobStatus` y recordar cómo leer el primer error.

## Decisión

1. El agente expone tres prompts MCP (`ui-check`, `remote-build`, `log-debug`) cuyo texto se arma en cada `prompts/get` a
   partir del estado real del host (trabajos, aplicaciones `app-run` y carpetas de lectura configuradas).
2. Los prompts y futuros recursos de solo lectura **no dan poderes nuevos**: solo describen y encadenan lo que ya exponen
   las herramientas activas. Un prompt solo aparece en `prompts/list` si sus herramientas de respaldo están configuradas
   (`ui-check` siempre; `remote-build` solo con trabajos activos y al menos un trabajo en el manifiesto; `log-debug` solo
   con `[files]` configurado).
3. El texto generado nunca incluye la clave de acceso, direcciones IP ni rutas fuera de las carpetas configuradas.
4. No se añade ninguna herramienta: `tools_count` sigue en nueve y `tools/list` no cambia. El endpoint `/status` lista los
   prompts activos en el campo `prompts`.

## Alternativas

- **Prompts estáticos en el cliente:** descartada; no conocen los trabajos ni las carpetas reales del host y se desactualizan
  al cambiar la configuración.
- **Herramientas compuestas nuevas (por ejemplo `RunAndReadLog`):** descartada; amplía el perfil de herramientas y duplica
  controles de seguridad ya resueltos en las herramientas existentes.
- **Exponer todos los prompts siempre:** descartada; anunciaría flujos de trabajos o archivos en hosts donde esas funciones
  están desactivadas.

## Consecuencias

- Un cliente MCP puede descubrir y pedir recetas listas para usar sin gastar llamadas previas para recordar el flujo ni
  adivinar nombres de trabajos o carpetas.
- Cada `prompts/get` consulta el estado actual del host, por lo que añadir un trabajo o aplicación al manifiesto se refleja
  sin reiniciar el cliente.
- Se mantiene el resto del ADR 0001: las mismas nueve herramientas, solo Tailscale, la misma clave y las mismas reglas de
  firewall.
