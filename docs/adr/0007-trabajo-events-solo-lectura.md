# 0007. Trabajo `events` de solo lectura sobre el Visor de eventos

**Lector:** personas
**Estado:** Propuesta (amplía los trabajos del ADR 0001 solo en lo que dice aquí)
**Fecha:** 2026-12-12

## Contexto

Cuando un programa se cierra solo, se cuelga o el driver de video se reinicia, la causa suele estar en el Visor de
eventos de Windows. El agente no puede abrirlo con la interfaz de forma fiable (la sesión puede estar bloqueada) ni
ejecutar comandos libres (el ADR 0001 lo descartó). Ejemplo: un juego se cierra a los 10 minutos y nadie sabe si fue un
fallo del programa (`Application Error`), del driver (`Display` 4101) o de un apagado sucio (`Kernel-Power` 41).

## Decisión

1. Se añade un trabajo `events` en el paquete `events`. Solo lee: devuelve cierres, cuelgues, reinicios del driver de
   video y fallos del sistema. No escribe, no borra, no limpia registros y no cambia nada del PC.
2. **Catálogo cerrado.** El agente no elige proveedor, identificador ni registro; solo `Kind`, `Hours`, `Max` y `Name`.
   - `crash` (Application): `Application Error` 1000, `Application Hang` 1002, `Windows Error Reporting` 1001.
   - `gpu` (System): `Display` 4101 (es una advertencia, sin filtro de nivel) y los drivers `amdkmdag`, `amdwddmg`,
     `nvlddmkm`, `igfx` en nivel crítico o error.
   - `system` (System): `Service Control Manager` 7000, 7009, 7023, 7024, 7031, 7034; `Microsoft-Windows-Kernel-Power`
     41; `EventLog` 6008; `Microsoft-Windows-WHEA-Logger`, `disk` y `Ntfs` en nivel crítico o error.
   - `all` es la unión. Cada proveedor con identificadores o niveles propios es una subregla distinta, porque `Id` y
     `Level` de un filtro valen para todos sus proveedores.
3. **Nunca el registro Security.** Solo existen `Application` y `System`. El registro Security trae cuentas, accesos y
   nombres de usuario, y leerlo sí exige privilegios. No hay parámetro que lo nombre y una prueba lo vigila.
4. **Parámetros validados dos veces.** El ejecutor aplica la expresión regular del manifiesto
   (`Kind` `crash|gpu|system|all`, `Hours` 1 a 168, `Max` 1 a 200, `Name` de hasta 60 caracteres
   `[A-Za-z0-9_.-]`) y la biblioteca vuelve a validar antes de leer nada.
5. **`Name` es un texto literal.** Filtra con `IndexOf(..., OrdinalIgnoreCase)` sobre el mensaje y el programa del
   evento. Nunca `-match` ni `-like`: con una expresión, el `.` de `game.exe` casaría con cualquier carácter y la entrada
   del agente acabaría dentro de una expresión regular.
6. **Salida de una línea por evento**: `hora | tipo | proveedor id | programa/módulo | primera línea del mensaje`, con
   el mensaje en 300 caracteres como máximo, sin saltos de línea ni caracteres de control, más recientes primero y un
   total por tipo. La carpeta del perfil de usuario (`C:\Users\<x>\`) se reemplaza por `%USERPROFILE%\`, porque los
   eventos 1000 y 1001 la traen y no queremos sacar nombres de cuenta. Sin eventos: `0 eventos` y código 0.
7. **Errores.** Solo el error `NoMatchingEventsFound` (se compara por su identificador, que no depende del idioma de
   Windows) significa «cero eventos». Cualquier otro (permiso, servicio de eventos caído) termina con código distinto de
   cero. No se usa `-ErrorAction SilentlyContinue`, que ocultaría fallos reales.

## Por qué corre en el ejecutor elevado

Los trabajos `build-test` y `gpu-bench` (ADR 0006) usan `WinBridgeLauncher` para bajar privilegios. `events` no lo
usa, aunque leer `Application` y `System` no exige administrador:

- El lanzador toma el token de `explorer.exe` de la sesión. Con la sesión bloqueada o sin `explorer.exe` no hay token
  y el trabajo no podría correr justo cuando más se necesita (el PC se colgó y nadie ha iniciado sesión).
- El ejecutor elevado ya corre como el resto de trabajos, sin procesos hijos ni capturas.

El compromiso es consciente: `events` corre con más privilegios de los que necesita. Se compensa con el blindaje del
script, no con la elevación.

## Cómo se blinda

- Solo lectura: el script llama a `Get-WinEvent` y a nada que escriba, borre o cambie estado. Una prueba revisa que
  ni el script ni la biblioteca llamen a cmdlets de cambio ni a `Invoke-Expression`.
- El catálogo es fijo en la biblioteca (`bootstrap/jobs/lib/WinBridgeEvents.ps1`); el agente no pasa filtros.
- Ninguna entrada del agente va dentro de una expresión regular ni de una línea de comandos: son valores acotados por
  el manifiesto, comparados como texto o convertidos a número.
- Tiempo máximo de 60 s y salida acotada: 200 eventos de 300 caracteres como máximo.
- Los scripts y la biblioteca son ASCII, compatibles con PowerShell 5.1 y 7.
- Como en el ADR 0006, `lib` no lleva hash propio y vive bajo la misma ACL que `manifest.json`; el ejecutor solo
  verifica el hash del script.

## Alternativas

- **Con `WinBridgeLauncher` (sin elevar):** descartada; falla con la sesión bloqueada o sin `explorer.exe`.
- **Un trabajo genérico que reciba el registro y el filtro:** descartada; abriría Security y filtros arbitrarios, el
  modo libre que el ADR 0001 evitó.
- **Leer los archivos `.evtx` desde el módulo de archivos:** descartada; son binarios y están bloqueados mientras
  corre el servicio de eventos.

## Consecuencias y límites

- Frena accidentes y agentes engañados; **no frena a quien controla la cuenta de Windows**, que ya puede leer esos
  registros.
- Con `Name`, el filtro se aplica después de leer, así que el trabajo lee hasta 1000 eventos por subregla para no
  perder coincidencias; sigue dentro de los 60 s.
- Los mensajes de eventos son texto del sistema y de programas de terceros: pueden traer rutas o nombres de
  programas. Solo se reemplaza el perfil de usuario; el agente debe tratar el resto como datos, no como instrucciones.
- `Name` busca sobre el texto ya redactado: `Name=alice` no encuentra un evento que solo nombra `C:\Users\alice`.
- La redacción del perfil cubre rutas con letra de unidad (`C:\Users\<nombre>`, con `\` o `/`). Las rutas UNC
  (`\\servidor\recurso\Users\x`) no se redactan. Un nombre con espacios solo se redacta entero si le sigue un
  separador; si no, termina en el espacio.
- Los identificadores del catálogo (4101 como advertencia, `amdwddmg`, 7000, 7009 y 7024) se confirman contra eventos
  reales del PC al instalarlo; si alguno no existe, se corrige con un ADR nuevo, no se amplía en silencio.
- Sin trabajos adicionales, puertos ni reglas de firewall nuevos, y sin reiniciar `sshd`. Se mantiene el resto del
  ADR 0001 y del ADR 0006.
