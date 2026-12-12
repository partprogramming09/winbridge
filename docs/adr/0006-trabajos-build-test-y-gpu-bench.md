# 0006. Trabajos opt-in `build-test` y `gpu-bench`, sin elevación

**Lector:** personas
**Estado:** Propuesta (amplía los trabajos del ADR 0001 y el ADR 0003 solo en lo que dice aquí)
**Fecha:** 2026-12-12

## Contexto

Un agente que desarrolla para Windows necesita compilar, probar y medir el rendimiento de una GPU en el PC, no solo
abrir ventanas. Hoy los trabajos corren con el ejecutor elevado: un proceso lanzado desde ahí hereda privilegios que un
compilador, un `dotnet test` o un benchmark no necesitan, y el agente no ve su salida ni su código de salida. Ejemplo:
una prueba que borra la carpeta equivocada lo haría con permisos de administrador.

Sin salida ni código de salida, el agente tampoco puede saber si la compilación falló ni por qué.

## Decisión

1. Se añaden dos trabajos **opt-in**, `build-test` y `gpu-bench`. Sin la configuración del dueño del PC no existen en el
   manifiesto y el agente expone exactamente lo de antes.
2. Corren **sin elevación**: el lanzador compartido (`bootstrap/jobs/lib/WinBridgeLauncher.ps1`) arranca el proceso con una
   copia del token de `explorer.exe` real de la sesión (integridad media, la del agente), con el entorno del usuario, dentro
   de un Job Object que mata todo el árbol al terminar o al agotarse el tiempo. Captura salida estándar, error y código.
3. Dos registros nuevos en el `manifest.json` de los paquetes, fusionados entre paquetes como `apps`:
   - `projects`: nombre (`[A-Za-z0-9_-]{1,40}`, sin duplicados ni diferencias solo de mayúsculas), carpeta con letra de
     unidad, `timeout_s` de 1 a 3600 y pasos `build`/`test` con `exe` absoluto y `args` como **lista**. Un `exe` fuera de
     Windows, Program Files y la carpeta de trabajos exige `sha256`.
   - `tools`: solo `presentmon` (`path` y `sha256` obligatorios). Cualquier otra clave es un error.
4. Un trabajo declara `"requires": "projects"` o `"requires": "tools.presentmon"` y solo entra en el manifiesto si ese
   registro existe. Otro valor es un error.
5. El agente nunca pasa un ejecutable ni una línea de comandos: elige un nombre de proyecto y el trabajo arma la línea
   con las reglas de `CommandLineToArgvW`.
6. `Root\lib` (el lanzador) **no lleva hash propio**: vive bajo la misma ACL de administradores que `manifest.json`, así que
   quien pudiera cambiarlo también podría cambiar el manifiesto y sus hashes. El ejecutor solo verifica el hash del script
   del trabajo.
7. La validación de rutas es por texto (letra de unidad, sin `/`, `..` ni `.`, sin UNC, sin `: * ? " < > |` después de
   la unidad y sin segmentos que acaben en punto o espacio) para que sea igual en Windows y en las pruebas de la Mac.
8. Dentro de una raíz de confianza, las carpetas donde escribe un usuario normal o el agente (`Temp`, `Tasks`, `tracing`,
   `Debug`, `System32\Tasks`, `System32\spool`, `inbox`, `cancel`) no cuentan como confianza: un `exe` ahí necesita
   sha256. Es una lista de exclusión y no puede ser completa.
9. La salida de un build se guarda hasta 1 MB por flujo; si pasa, se queda con la parte final, que es donde está el error.

## Alternativas

- **Ejecutar elevado y bajar privilegios dentro del script:** descartada; el error de una sola línea deja todo elevado.
- **Pasar la línea de comandos completa desde el agente:** descartada; es el modo shell libre que el ADR 0001 evitó.
- **Un hash por cada archivo de `lib`:** descartada; no añade defensa frente a quien ya escribe en `Root`.

## Consecuencias y límites

- Frena accidentes y agentes engañados; **no frena a quien controla la cuenta de Windows**: esa cuenta ya puede ejecutar
  lo mismo sin pasar por aquí. El proyecto registrado y el `exe` los decide el dueño al instalar.
- Un `exe` dentro de una carpeta de confianza se ejecuta sin hash; vale lo que valga esa carpeta.
- El instalador copia `lib\*.ps1` desde la carpeta del paquete, que la cuenta del agente puede escribir. Por eso
  `-RunnerSha256` sigue siendo la comprobación obligatoria del paquete verificado. El instalador lee cada script y cada
  archivo de `lib` una vez, escribe esos mismos bytes y comprueba la copia contra su hash: cierra la carrera durante la
  copia, no prueba que `lib` sea el del paquete verificado.
- Si el `exe` de un paso es `.cmd` o `.bat`, `cmd.exe` vuelve a interpretar `& | ^ %` en los argumentos. Hoy los argumentos
  los escribe el dueño en el manifiesto y el agente no los toca, así que no hay riesgo; si algún día el agente pasa
  valores, hay que rechazar esos `exe`.
- `RunCapture` guarda su resultado en campos estáticos: sirve porque el ejecutor corre un trabajo a la vez.
- Un hijo suelto (por ejemplo `VBCSCompiler`) se termina con el Job Object y no cuelga el trabajo; la lectura de salida
  espera como máximo 5 s.
- Sin trabajos, puertos ni reglas de firewall nuevos, y sin reiniciar `sshd`. Se mantiene el resto del ADR 0001.
