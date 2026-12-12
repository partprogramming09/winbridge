# 0004. Espera y captura opcionales tras Click, Type y Shortcut

**Lector:** personas
**Estado:** Aceptada (enmienda el ADR 0001 solo en lo que dice aquí)
**Fecha:** 2026-12-11

## Contexto

El [ADR 0001](0001-perfil-estricto-solo-tailscale.md) fija nueve herramientas de escritorio. En el uso medido entre
noviembre y diciembre de 2026, casi todas las acciones de interfaz siguen el mismo patrón: `Click` (o `Type`, o
`Shortcut`), después `Wait` y después `Snapshot` para ver el resultado. Son tres viajes por acción, y `Wait` se llamó 20
veces solo para esperar entre una acción y su captura.

Ejemplo: abrir un menú y comprobar que se abrió hoy son tres llamadas: `Click`, `Wait` de 500 ms y `Snapshot`. Con este
cambio es una sola: `Click` con `waitMs: 500` y `snapshot: true`.

## Decisión

1. `Click`, `Type` y `Shortcut` aceptan dos parámetros **opcionales**: `waitMs` (entero de 0 a 10.000) y `snapshot` (bool).
2. Con `waitMs`, la herramienta espera ese tiempo después de la acción y antes de responder. Con `snapshot: true`, añade a
   la respuesta la misma imagen que devolvería `Snapshot`.
3. La espera y la captura usan el código de `Wait` y de `Snapshot`; no hay una segunda forma de capturar la pantalla.
4. Sin estos parámetros, la respuesta es idéntica a la de antes.
5. Si la acción se hizo y la captura falla (por ejemplo, con la sesión bloqueada), la respuesta dice que la acción sí se
   ejecutó y por qué falta la captura. Un `waitMs` fuera de rango se rechaza **antes** de actuar.
6. No se añade ninguna herramienta: `tools_count` sigue en nueve y `winbridge status` no cambia.

## Alternativas

- **Una herramienta nueva `ClickAndSnapshot`:** descartada; amplía el perfil y duplica tres herramientas.
- **Recetas en el CLI que encadenan las tres llamadas:** no ahorra viajes de red ni tokens para un agente que usa MCP.
- **Dejarlo como está:** descartada; es el patrón más repetido del uso real.

## Consecuencias

- Una llamada puede tardar hasta 10 s más; el tope evita usarla como `Wait` largo.
- La respuesta con captura pesa lo mismo que un `Snapshot`, pero ahorra dos viajes y el texto de esas dos respuestas.
- Se mantiene el resto del ADR 0001: las mismas nueve herramientas, solo Tailscale, la misma clave y las mismas reglas de
  firewall.
