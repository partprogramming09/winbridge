# 0009. La skill de WinBridge servida por el propio agente (extensión Skills de MCP)

**Lector:** personas
**Estado:** Aceptada (2026-12-13; amplía los recursos de solo lectura del ADR 0005 solo en lo que dice aquí; no añade herramientas)
**Fecha:** 2026-12-13

## Contexto

La skill `skill/claude/winbridge/SKILL.md` enseña a un agente a usar WinBridge: qué herramienta sirve para cada tarea,
recetas y errores comunes. Hoy cada persona la instala a mano (copia o enlace en `~/.claude/skills/`), y una skill
instalada así se queda vieja cuando el agente cambia: le faltaron durante semanas los trabajos `app-run`, `ui`,
`build-test`, `gpu-bench` y `events`.

MCP tiene una extensión oficial, `io.modelcontextprotocol/skills` (SEP-2640), para que un servidor sirva sus propias
skills. El servidor declara la capacidad `resources` y la extensión, responde `skills/list` y `skills/get`, y entrega los
archivos por `resources/read` con URIs `skill://`. Cada entrada lleva un manifiesto con el SHA-256 y el tamaño de cada
archivo. Claude Code la admite desde la 2.1.331 (beta pública) y nombra la skill `<servidor>:<skill>`.

El SDK que ya usa el agente, `github.com/modelcontextprotocol/go-sdk` v1.9.1, trae lo necesario:
`ServerCapabilities.AddExtension` y `AddReceivingCustomMethod`, que rechaza un método que tape uno estándar. Además
soporta la revisión `2026-07-28` (`server/discover`), que es la que exige la extensión. El agente ya sirve recursos
(`winbridge://jobs/<id>/log`, ADR 0005).

## Decisión

1. El agente declara `io.modelcontextprotocol/skills` con un objeto vacío (sin `directoryRead`) y responde
   `skills/list` y `skills/get` con una sola skill: `skill://winbridge/SKILL.md`.
2. **Contenido fijo, incrustado en el binario.** Los bytes se compilan dentro del agente (`go:embed`). El manifiesto
   (SHA-256 y tamaño) se calcula de esos bytes al arrancar. No se lee nada del disco del PC, no hay plantillas y no se
   usa `"resources": "dynamic"`.
3. **Una sola fuente.** `go:embed` no puede salir del módulo `agent/`, así que hay una copia en `agent/`. Un test falla
   si esa copia difiere de `skill/claude/winbridge/SKILL.md`, para que no se separen.
4. **Solo lectura y siempre presente.** Leer la skill no cambia nada del PC. No pide `[files]`, `[jobs]` ni ningún
   bloque opcional; es igual en todos los hosts. Se sirve aunque la sesión de Windows esté bloqueada.
5. **Sin herramientas nuevas.** El perfil estricto del ADR 0001 no cambia: `skills/list`, `skills/get` y
   `resources/read` son métodos de protocolo, no herramientas que el modelo pueda llamar para actuar.
6. **Errores del contrato.** Una URI desconocida devuelve `-32602` (parámetros no válidos), como pide la extensión.
7. La skill de `skill/claude/` y su instalación a mano siguen funcionando para clientes sin la extensión.

## Consecuencias

- Quien conecta el MCP recibe la skill de la misma versión que el agente, sin instalar nada. Al actualizar el agente se
  actualiza la skill.
- El agente no se vuelve más poderoso: entrega un texto fijo que ya es público en el repositorio.
- La skill mezcla comandos de la CLI de la Mac (`winbridge jobs run`) con herramientas MCP. Un cliente que solo tenga
  el MCP usará la parte de herramientas. Si eso confunde, se separa en otra entrada del manifiesto, con otro ADR.
- Hay que mantener dos copias en sincronía; el test del punto 3 lo vigila.
- La extensión está en beta en los clientes. Si cambia el formato de `skills/list`, se ajusta el agente; el contenido
  no cambia.

## Alternativas descartadas

- **Solo instalar a mano (enlace o copia).** Funciona hoy, pero se queda vieja y cada máquina lo hace por su cuenta.
- **Plugin de Claude Code con skill y `.mcp.json`.** Sirve solo a Claude Code y obliga a publicar e instalar el plugin.
- **Prompts MCP (ADR 0005).** Ya existen como recetas, pero el cliente no los carga como skill ni los ofrece solo.
- **Leer `SKILL.md` del disco del PC.** Añadiría una ruta legible por la red y un contenido que puede cambiar sin que
  cambie el agente.

## Resultado (2026-12-13)

- El agente Go declara `io.modelcontextprotocol/skills`, responde `skills/list` y `skills/get`, y sirve
  `skill://winbridge/SKILL.md` por `resources/read` con MIME `text/markdown`. Cada entrada lleva `digest` (SHA-256),
  `size`, `ttlMs` 300000 y `cacheScope` public.
- El texto está incrustado en el paquete `agent/internal/skills/` (copia de `skill/claude/winbridge/SKILL.md`); un test
  falla si la copia difiere del original.
- Se activa con `server.Options.Skills` en `winbridge-agent`. La imagen de solo descripción (`winbridge-describe`) no la
  anuncia.
- No añade herramientas: el perfil estricto sigue en 9.
- Probado en el PC real el 2026-12-13 (versión 0.3.2+45aab98).
- **Limitación:** Claude Code 2.1.346 todavía no pide `skills/list`, aunque negocia el protocolo 2026-07-28. En ese
  cliente la vía sigue siendo el enlace `~/.claude/skills/winbridge` al directorio `skill/claude/winbridge` del repo.
