# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · **Español** · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether conecta un Hub autohospedado con Workers instalados en Windows y macOS. Desde el navegador o el teléfono puedes abrir sesiones, enviar tareas, resolver solicitudes de aprobación y seguir el progreso en directo. Las tareas se ejecutan en el equipo de destino. Hay clientes web, iOS, Android y HarmonyOS NEXT.

[Instalación rápida](README.md#quick-start-from-source) · [Actualizaciones](README.md#how-updates-work) · [Comandos de instalación por escenario (en inglés)](README.md#install-the-hub-or-worker)

## Consola de escritorio para Windows

Extrae `AgentTether-Windows-Desktop.zip` en la carpeta que prefieras. Abre `AgentTether.exe` en equipos Intel o AMD x64 y `AgentTether-arm64.exe` en equipos ARM64. Mantén `hub-url.txt` junto al ejecutable y escribe en él la dirección HTTPS de tu Hub. Tras iniciar sesión, selecciona el nombre del espacio en la parte superior derecha para cambiarlo o administrarlo. Conserva `hub-url.txt` al actualizar. [Cómo compilar el paquete (en inglés)](README.md#windows-desktop-console)

## Elegir el modo de conexión

| Modo | Cuándo elegirlo | Dónde se guardan los datos |
| --- | --- | --- |
| Hub local o en la LAN | Los dispositivos acceden al Hub por una red privada | El Hub local |
| Tailscale Serve | Los clientes y Workers comparten una tailnet | El mismo Hub |
| Tailscale Funnel | Necesitas una URL pública para el navegador del teléfono | El mismo Hub |
| HTTPS directo en una IP pública | El equipo público ejecuta el Hub y gestiona las sesiones | El Hub del equipo público |
| Retransmisor autohospedado | Un equipo público reenvía las conexiones a un Hub privado | El Hub privado |
| Proxy HTTPS propio | Ya tienes una configuración de TLS y WebSocket | El Hub detrás del proxy |
| Alta disponibilidad con dos Hubs | Una sede debe asumir el servicio para los Workers accesibles tras un fallo | Historial sincronizado en el SQLite de cada Hub |

La **alta disponibilidad** indica qué fallos puede tolerar un despliegue. Un **clúster** es un conjunto de nodos coordinados. Varias entradas que llegan a un mismo Hub ofrecen redundancia de acceso. La alta disponibilidad entre dos Hubs requiere replicar el estado y transferir el servicio. Un equipo público que ejecuta el Hub es un **Hub autohospedado**. Si reenvía las conexiones a otro equipo que ejecuta el Hub, es un **retransmisor autohospedado**.

## Opciones de instalación y puertos locales

El ZIP general incluye un [Hub nativo](README.md#native-single-hub) para Windows, Linux y macOS. Define la dirección y el puerto de escucha local con `AGENTTETHER_LISTEN`. En el Hub principal nativo de Windows, `-ProxyPort` selecciona el puerto HTTP local y `-AdminPort` el de administración. [Puertos locales de Docker y ejemplos de proxy inverso](README.md#choose-local-service-ports)

Los pasos siguientes corresponden a Docker.

Ejecuta los comandos desde la raíz del repositorio. Necesitas Bash, OpenSSL, curl, Docker y Docker Compose v2.24.4 o posterior. En Windows, puedes usar Bash en WSL con la integración de Docker Desktop activada. El script crea un proyecto de Compose dedicado y muestra la URL privada, el certificado de CA y la ruta del archivo con el token de administración.

### Hub local o en la LAN

```sh
./scripts/self-host.sh local
```

La consola privada está en `https://localhost:8443` de forma predeterminada. Confía en el certificado de CA generado desde tu dispositivo de administración e inicia sesión con el token del archivo. Abre **设备 → 添加电脑** para emparejar un Worker. Para que una instalación nueva sea accesible desde la LAN, indica la IPv4 privada del equipo que aloja el Hub.

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./scripts/self-host.sh local
```

Conserva la URL privada que usaron los Workers al emparejarse. Al repetir el comando se reutilizan el token, los certificados y los volúmenes.

### HTTPS directo en una IP pública

Apunta el DNS de la URL móvil a la IP pública del Hub y permite el acceso externo a TCP 80 y 443. Si hay NAT, reenvía esos puertos al equipo que ejecuta el Hub. Un registro de solo DNS permite la conexión directa. Caddy obtiene y renueva los certificados públicos cuando el equipo queda accesible.

```sh
./scripts/self-host.sh public phone.example.com
```

Si los Workers de otras redes necesitan una conexión directa, añade un nombre DNS propio para su interfaz autenticada con la misma IP pública.

```sh
./scripts/self-host.sh public phone.example.com worker.example.com
```

En la consola privada, genera el QR en **设置 → 连接手机 → 外网手机浏览器** y escanéalo con el teléfono. Empareja los Workers con una invitación. El acceso móvil, la interfaz de Worker y la consola privada tienen entradas separadas. Cuando el DNS y el certificado estén listos, prueba la URL móvil desde otra red.

### Retransmisor autohospedado

Apunta `phone.example.com` a la IP pública de la pasarela, abre TCP 80 y 443 y ejecuta este comando en ella.

```sh
./scripts/self-host.sh relay phone.example.com
```

Transfiere de forma privada el archivo `relay.invite` al equipo del Hub privado. El archivo contiene el token del retransmisor. Ejecuta allí:

```sh
./scripts/self-host.sh connect /path/to/relay.invite
```

El conector sale desde el Hub privado hacia la pasarela por WSS en el puerto 443. La pasarela reenvía la web móvil y su canal en directo. El Hub privado ofrece la administración y la conexión de los Workers. Para acoplar un Hub ya instalado, conserva el proyecto de Compose y el volumen. Sigue [el procedimiento para despliegues existentes](README.md#relay-phone-traffic-to-a-private-hub).

## Tailscale y HTTPS propio

- **Serve**. En la [instalación manual](README.md#start-the-hub), configura `AGENTTETHER_PUBLIC_URL` con `https://<nodo>.<tailnet>.ts.net`. Habilita HTTPS en la tailnet y ejecuta `tailscale serve --bg http://127.0.0.1:8080` en el host. [Documentación oficial](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel**. Sigue [los pasos de publicación](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel) para unir el nodo a la tailnet y publicar el socket de web móvil con un nombre `.ts.net` dedicado. Genera el QR desde la consola privada.
- **HTTPS propio**. Sigue [la instalación manual](README.md#start-the-hub) y configura el proxy HTTPS para que reenvíe las solicitudes HTTP y las conexiones WebSocket al servicio local.

## Teléfono y Workers

- Los navegadores y HarmonyOS NEXT pueden abrir la web móvil pública. Los clientes nativos de iOS y Android se emparejan mediante el Hub privado. [Conectar el teléfono](README.md#open-the-control-console)
- Instala el Worker con [una invitación](README.md#pair-and-authorize-a-computer) en la cuenta de usuario que tiene acceso a los proyectos.
- Usa [las actualizaciones firmadas](README.md#manage-signed-worker-updates) para distribuir nuevas versiones desde el Hub. El [manual completo en inglés](README.md) incluye sesiones, aprobaciones, notificaciones y verificación.

## Alta disponibilidad con dos Hubs

Cada Hub guarda su propia base de datos SQLite. Ambos sincronizan las sesiones, los archivos adjuntos, las tareas y sus confirmaciones. Si el nuevo Hub se desconecta, el Hub existente atiende a los Workers que puedan conectarse.

Los Hubs sincronizan los Workers registrados. Para un Worker nuevo, genera la invitación en el Hub que elijas. [Pasos de instalación](README.md#dual-hub-high-availability)
