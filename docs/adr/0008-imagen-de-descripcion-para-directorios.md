# 0008. Imagen Docker de solo descripción para directorios MCP

**Lector:** personas
**Estado:** Aceptada
**Fecha:** 2026-12-12

## Contexto

Los directorios públicos de servidores MCP (como Glama) construyen una imagen Docker del repositorio y la ejecutan por `stdio` para inspeccionar sus herramientas (`initialize`, `tools/list`, `prompts/list`, `resources/list`) y calificar la calidad de sus descripciones.

La imagen anterior abría HTTP en `0.0.0.0` con `winbridge-agent`, lo que exponía un servidor pensado solo para Windows y Tailscale (ADR 0001) en un contenedor Linux sin escritorio.

## Decisión

1. **Binario dedicado (`winbridge-describe`)**: la imagen Docker compila y ejecuta únicamente `agent/cmd/winbridge-describe` sobre `mcp.StdioTransport`: no abre sockets ni puertos (`EXPOSE` prohibido) y la prueba se corre con `--network none` y con usuario `nonroot`.
2. **Solo descripción**: el binario reutiliza `server.NewMCPServer` con el perfil de nueve herramientas (`profile.Tools`) para garantizar descripciones, anotaciones e instrucciones idénticas a las del agente real.
3. **Sin control ni datos del contenedor**: implementa un `desktop.Desktop` propio que devuelve siempre el error `"WinBridge controls a Windows desktop: install it on Windows (see https://github.com/partprogramming09/winbridge); this image only describes the tools"`, sin usar `desktop.Stub` ni exponer información del entorno Linux.
4. **Por qué no reutilizar `winbridge-agent`**: `winbridge-agent` está diseñado para servir HTTP/SSE sobre Tailscale y requiere configuración de red, claves y subsistemas de Windows (`Tasks`, `Gateway`, `Jobs`, `Files`, `Procs`, `Diag`).

## Consecuencias

- Cualquier directorio MCP puede construir la imagen y listar exactamente las 9 herramientas por `stdio` con `--network none`.
- Quien intente usar el contenedor para controlar un PC recibe el mensaje de error indicando que debe instalar WinBridge en Windows. La única excepción es `Wait`, que no toca el escritorio: solo espera los segundos pedidos.
