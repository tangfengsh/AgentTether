# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · **Español** · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether conecta un Hub autohospedado con Workers instalados en Windows, macOS y Ubuntu Desktop. Desde el navegador o el teléfono puedes abrir sesiones, enviar tareas, resolver solicitudes de aprobación y seguir el progreso en directo. Las tareas se ejecutan en el equipo de destino. Hay clientes web, iOS, Android y HarmonyOS NEXT.

[Instalación rápida](#local-start) · [Instalar desde el código fuente](README.md#quick-start-from-source) · [Actualizaciones](README.md#how-updates-work) · [Comandos de instalación por escenario (en inglés)](README.md#install-the-hub-or-worker)

<a id="local-start"></a>

## Iniciar el Hub y el Worker en el mismo equipo

Al vincular un Worker nuevo, se sincronizan por defecto las sesiones locales anteriores y nuevas del agente. Por defecto solo el propietario del Hub puede verlas. En los ajustes de uso compartido se conceden por separado los permisos de consulta, control y aprobación de tareas locales. Los dos últimos requieren el primero. Si seleccionas proyectos, solo se muestran sesiones cuyo ID de proyecto coincida. Para desactivarlo, desmarca la sincronización en **Dispositivos → Añadir equipo** o usa `-observe-agents=false` con `install` o `pair`.

Elige el paquete de inicio en la [página de descargas beta](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta). Sustituye `BUILD` por el número de compilación y verifica el archivo con `SHA256SUMS-BUILD.txt` de esa compilación. Si ya tienes un Hub, usa un cliente para conectarte o abre «Dispositivos → Añadir equipo» para añadir solo el Worker.

**Windows**. Haz doble clic en `AgentTether-Start-BUILD.cmd` como usuario estándar. El iniciador selecciona x64 o ARM64, descarga y verifica el paquete y abre la consola. Inicia sesión y pega en el iniciador el comando de un solo uso de «Dispositivos → Añadir equipo» para vincular el Worker. Mantén abierta la ventana del Hub. Los datos se guardan en `%LOCALAPPDATA%\AgentTetherQuickStart\data`. No necesitas Git, Docker ni WSL.

**macOS**. Extrae todo el contenido de `AgentTether-Start-macOS-BUILD.zip` y haz doble clic en `Start.command`. Funciona en equipos con chip de Apple o Intel sin Docker. El Worker se vincula automáticamente y puede pedir acceso al llavero. Apple no ha notarizado la beta y macOS podría bloquear su ejecución. Los datos se guardan en `~/Library/Application Support/AgentTetherQuickStart`.

**Ubuntu Desktop**. Descarga el DEB de tu arquitectura (amd64 o arm64) y ejecuta este comando desde la carpeta de descargas.

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

Inicia sesión en el escritorio como usuario normal, desbloquea el depósito de claves de GNOME y abre **AgentTether Local** desde el menú de aplicaciones. El Worker se vincula automáticamente. Los datos se guardan en `~/.local/share/AgentTetherQuickStart`. El paquete no instala servicios del sistema. En servidores sin entorno gráfico, usa el [Hub nativo](README.md#native-single-hub).

Solo puedes acceder a `https://localhost:19443` desde este equipo. Inicia sesión con el token de administración de `hub.env` en la ruta que muestra la terminal. El certificado de la CA local está en `admin-tls/root.crt`. En macOS y Ubuntu, mantén abierta la terminal. Pulsa Ctrl+C para detener ambos procesos. Los datos se conservan al reiniciar.

## Responder a las preguntas de Codex

En el teléfono o el ordenador, abre **Approvals** o elige **View question** en la conversación original. Selecciona una opción o escribe tu respuesta y pulsa **Submit answer** para cada pregunta. El Worker comprueba que la conversación admita respuestas remotas y que la pregunta siga pendiente. La respuesta se envía solo al turno original, sin iniciar otro turno ni aprobar comandos.

También puedes responder en la tarjeta de la conversación original. La pregunta se marca como respondida cuando Codex confirma la recepción.

Si no se puede acceder al turno original y se confirma que la respuesta no se envió, puedes revisarla y ponerla en cola. Se espera hasta 15 minutos a que termine el turno para enviarla como mensaje normal en la misma conversación. Si ya terminó, puedes copiar la respuesta desde la tarjeta al cuadro vacío y enviarla manualmente.

## Responder a las preguntas de Claude Code

Actualiza el Hub y el Worker y pulsa **View question** en el móvil. Las tareas iniciadas desde AgentTether permiten responder directamente. Para recibir respuestas en el turno original de una terminal que abras manualmente, configura `claude-hooks` según la [guía técnica](README.md#answer-claude-code-questions).

Si aparece **Takeover required**, elige la respuesta y pulsa **Review answer**. Solo al pulsar **Confirm takeover and send** se cierra el proceso local de Claude Code y se envía la respuesta como un mensaje nuevo en la misma sesión. Esta opción está disponible para terminales interactivas de macOS y sesiones de Claude en segundo plano que el Worker pueda verificar. Si aparece **View only**, responde en la terminal original.

## Codex Skills

Actualiza ambos Hubs y todos los Workers. En el móvil o el escritorio, abre **设置 → 技能中心 → Worker 管理**. Selecciona **设置目录** o **对比与设置** e indica una ruta absoluta propia de cada equipo. **对比目录** solo lee nombres y huellas de archivos. Un Worker sin configurar no busca Skills por su cuenta.

Elige los agentes, las Skills locales que vas a subir, las que vas a descargar del Hub y las idénticas que quieres reutilizar. Si hay diferencias, se conserva la versión local por defecto. Revisa los datos privados antes de confirmar. Las nuevas asignaciones se sincronizan en ambas direcciones. Se conservan archivos y enlaces simbólicos originales. **管理安装** muestra la ruta de la copia independiente. Cambia las asignaciones y los modos en **共享技能库** y restaura versiones en **版本历史**. [Guía completa](README.md#sync-codex-skills-across-workers)

## Varios Hubs y acceso compartido

Al vincular un teléfono o un equipo de escritorio, elige al propietario del Hub o a un miembro existente. El código del propietario otorga acceso total y solo debe usarse en sus propios dispositivos. Un nuevo código de miembro sustituye la invitación pendiente de esa persona. Comprueba el nombre antes de confirmar. En las sesiones de inicio de sesión puedes ver quién usa cada dispositivo y desconectarlo por separado.

Los propietarios y miembros pueden cambiar de Hub en **Ajustes → Cambiar a otro Hub**. En Windows, usa **Administrar Hubs guardados** para añadir o renombrar conexiones. El principal y su réplica aparecen juntos si se confirma el emparejamiento y usan la misma cuenta. El propietario y el miembro compartido mantienen accesos separados. En el navegador usa nombres de host distintos para Hubs independientes. Actualiza ambos nodos y el Worker. Desde el Hub principal invita a personas de confianza a todo el Hub o a Workers concretos y configura proyectos, tareas, Git y Skills. La invitación sirve una vez durante diez minutos. Cada miembro solo necesita el cliente. Se conservan las sesiones y los emparejamientos existentes.

En un Hub emparejado, alternar entre la conexión principal y la de respaldo solo cambia la dirección. Al cambiar a otro Hub se muestran sus propios equipos y sesiones.

Los miembros y propietarios usan el mismo formulario para asignar tareas. Se selecciona un equipo disponible y se muestran los proyectos, agentes, modelos y opciones de Git autorizados. Puedes buscar proyectos por nombre.

El propietario ve todas las conversaciones del Hub, las estadísticas por miembro y puede filtrar por autor. Por defecto cada miembro solo ve sus tareas en proyectos autorizados. Ver, controlar y aprobar tareas ajenas requiere permisos separados. Los espacios personales y el archivo solo afectan a la vista propia. Se puede buscar en el historial y revisar los cambios de la copia de cada tarea. Tras actualizar el Hub y el Worker, las preguntas de seguimiento reanudan la misma sesión de Codex o Claude Code en su directorio original, con los cambios preparados, pendientes y los archivos sin seguimiento. No se repiten automáticamente pull, commit, push ni la creación de PR. En tareas antiguas sin historial nativo, la primera pregunta puede usar extractos de la conversación. Si falta el directorio, la ejecución se detiene.

Cada tarea usa una copia de Git independiente. Por defecto usa las credenciales del Worker y el nombre y correo del miembro confirmados por el propietario. Actualiza el Hub y el Worker y concede «Reuse this computer’s agent» solo a miembros de confianza. Pueden usar la sesión de Codex del equipo sin otra clave de API y el uso cuenta para el límite de esa cuenta. El Worker comprueba el permiso del equipo y del turno antes de iniciar o renovar la sesión. El archivo de acceso y el token de renovación no se copian al directorio de la tarea ni al Hub. Se requiere una versión de Codex compatible con el inicio de sesión externo. Si ya hay una clave de API de Codex, tiene prioridad. Claude Code conserva la configuración del proveedor. La réplica deniega el acceso si no puede verificar los permisos con el principal. Las carpetas separadas bajo una misma cuenta del sistema no aíslan código no confiable. Usa una cuenta restringida o un Worker dedicado. [Más detalles](README.md#hub-sharing)

## Herramientas de sesión en el móvil

Actualiza el Hub, el Worker y el cliente juntos. Mantén pulsada una sesión reciente o abre «⋯» para fijarla, marcarla como favorita o no leída, darle un alias u ocultarla en este dispositivo. Busca mensajes anteriores, cita un fragmento o usa `/` para elegir instrucciones globales, del proyecto o Skills del equipo. La cola admite hasta 30 instrucciones de texto que puedes ordenar, editar y combinar. Inicia la cola y mantén el Hub en primer plano. Solo avanza cuando el turno anterior termina con éxito. Se pausa al editar, ante un fallo o si falta confirmación. Envía los adjuntos directamente.

En iOS y Android, **Ajustes → Sesiones de varios Hubs** reúne sesiones recientes y aprobaciones de los Hubs con sesión iniciada. Cada par principal y de respaldo aparece una vez por cuenta. El navegador mantiene un inicio de sesión por sitio. Puedes elegir categorías de avisos, silenciar sesiones y consultar la última cuota comunicada por Codex.

El propietario del Hub puede buscar archivos por nombre en proyectos registrados que admiten tareas, ver o descargar textos e imágenes compatibles de hasta 1 MiB y citar rutas con `@`. El terminal independiente está desactivado por defecto. Al activarlo, el propietario obtiene los permisos de la cuenta del Worker en el sistema, incluso fuera del proyecto. La vista previa usa Chromium o Chrome y solo permite GET dentro de la ruta local compartida. Puedes interactuar con la página y añadir una captura anotada al borrador como PNG.

En el Worker ejecuta solo los comandos que necesites. Sustituye `repo` y la URL. En Windows usa `agenttether-worker.exe`. Omite `-enable` para desactivar el terminal. Añade `-disable` al segundo comando para dejar de compartir la página.

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

[Referencia técnica](README.md#phone-session-tools)

## Consola de escritorio para Windows

En Windows, pulsa el nombre del Hub junto a AgentTether o usa **Ctrl+Mayús+H**. La lista muestra nombres, cuentas y direcciones completas. La aplicación recuerda el último Hub y conserva la dirección de `hub-url.txt`. Añade o renombra los Hubs en **Configuración → Administrar Hubs guardados**. Si la página no carga, pulsa **Alt+Espacio** y elige **切换到其他 Hub**.

Extrae `AgentTether-Windows-BUILD.zip` en la carpeta que prefieras. Abre `AgentTether.exe` en equipos Intel o AMD x64 y `AgentTether-arm64.exe` en equipos ARM64. Mantén `hub-url.txt` junto al ejecutable y escribe en él la dirección HTTPS de tu Hub. Tras iniciar sesión, selecciona el nombre del espacio en la parte superior derecha para cambiarlo o administrarlo. Conserva `hub-url.txt` al actualizar. [Cómo compilar el paquete (en inglés)](README.md#windows-desktop-console)

Tanto el propietario como los miembros pueden actualizar el cliente de Windows desde **Configuración → Aplicación de escritorio**. Si no hay un canal configurado, descarga el paquete desde el Hub, cierra la aplicación y sustituye solo el ejecutable. Conserva `hub-url.txt` y el certificado. [Publicación automática en el Hub](README.md#rolling-beta)

Si falla la instalación o el reinicio, descarga la herramienta de reparación en **Configuración → Aplicación de escritorio**. Cierra todas las ventanas de la aplicación, ejecuta `AgentTether-Upgrade.exe` y selecciona el programa original. Si la herramienta no está disponible, extrae el ZIP y sustituye solo el ejecutable correspondiente. Conserva `hub-url.txt` y el certificado si lo hay.

En Settings → Pair the desktop app, elige la dirección que aparece en Windows, genera el enlace de un solo uso y cópialo. Si hay una dirección pública, se selecciona de forma predeterminada. Solo la dirección de administración admite contraseñas.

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
- En los ajustes de HarmonyOS NEXT puedes cambiar entre los Hubs personales y compartidos guardados en el teléfono y ver la versión de la app (desde 1.0.0) y la interfaz del Hub actual (desde OTA 1). La app comprueba la interfaz al iniciarse, al volver al primer plano y al buscar actualizaciones. Se actualiza automáticamente cuando terminas de editar los borradores o de grabar. El HAP se actualiza por su canal de instalación. Es posible que debas iniciar sesión de nuevo. Al volver desde el inicio, la aplicación pasa a segundo plano.
- Instala el Worker con [una invitación](README.md#pair-and-authorize-a-computer) en la cuenta de usuario que tiene acceso a los proyectos.
- Usa [las actualizaciones firmadas](README.md#manage-signed-worker-updates) para distribuir nuevas versiones desde el Hub. El [manual completo en inglés](README.md) incluye sesiones, aprobaciones, notificaciones y verificación.

**Modelo por tarea.** Actualiza el Hub y el Worker. Al crear una tarea o enviarla desde una conversación, elige el equipo y el agente. En **Model**, abre **Agent default** y selecciona un modelo disponible. Con Codex también puedes elegir el nivel de razonamiento. Pulsa **Apply settings** para aplicar la selección solo a esta tarea. Si cambias de equipo o agente, se restablece el valor predeterminado. [Guía de tareas](README.md#dispatch-an-agent-task)

## Flujos con varios bots

En **Ajustes → Administrar bots** o **Nueva tarea → Administrar bots**, el propietario añade o duplica bots y configura el equipo, el agente, el rol, las instrucciones, la memoria y los nombres de las carpetas de las habilidades necesarias. Los miembros con permiso para usar bots pueden elegirlos o usar la selección automática. Para delegar subtareas también necesitan permiso de orquestación. El equipo carga las habilidades locales según los permisos del miembro y del equipo. Si falta una habilidad obligatoria o su autorización, el bot no se inicia. Las tareas normales, las transferencias entre bots y las preguntas de seguimiento usan el mismo permiso de reutilización del equipo. Cada bot puede funcionar sin una clave de API propia.

Asigna un bot por rol y equipo. Cada proyecto puede cambiar roles concretos y elegir entre asignar automáticamente, pedir confirmación o seguir con el agente actual. Al pedir una revisión de requisitos o pegar un enlace de PR, comprueba la selección y cámbiala solo para esa tarea si lo deseas. El agente y las habilidades locales deciden cuándo delegar y el resultado vuelve a la tarea original.

Actualiza los Hubs y Workers. En el móvil o escritorio, abre **Ajustes → Flujos entre equipos** y vincula los proyectos Git con el mismo commit de base. Elige una plantilla y uno o varios bots por etapa. Los equipos pueden trabajar en paralelo y cada Worker ejecuta una tarea a la vez. Guarda el equipo, las instrucciones de rol y los valores del proyecto. La selección de modelo sigue el orden de tarea, bot, proyecto y agente. Revisa el plan antes de iniciar. Los defectos de código confirmados permiten de 0 a 3 revisiones automáticas antes de la aceptación manual. Tras cada corrección se repiten la revisión y las pruebas en el nuevo commit. El Worker detiene el flujo si un informe de aprobación o defecto omite el hash completo de HEAD o indica otro commit. Consulta la [guía completa](README.md#multi-bot-workflows).

## Alta disponibilidad con dos Hubs

Cada Hub guarda su propia base de datos SQLite. Ambos sincronizan las sesiones, los archivos adjuntos, las tareas y sus confirmaciones. Si el nuevo Hub se desconecta, el Hub existente atiende a los Workers que puedan conectarse.

Si ya tienes un Hub principal nativo en Windows, ejecuta `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive` como administrador desde la carpeta del paquete de dos Hubs descomprimido. El Hub principal se detiene brevemente para trasladar solo la base de datos SQLite a Program Files en la unidad local del sistema con NTFS. El programa, la configuración y los registros permanecen en su lugar. Las siguientes actualizaciones usan la base indicada por `AGENTTETHER_DB` en `hub.env` y conservan la copia anterior para poder volver atrás.

Los Hubs sincronizan los Workers registrados. Para un Worker nuevo, genera la invitación en el Hub que elijas. [Pasos de instalación](README.md#dual-hub-high-availability)
