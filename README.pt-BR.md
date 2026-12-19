# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · **Português (Brasil)** · [MIT](LICENSE)

O AgentTether conecta um Hub auto-hospedado a Workers instalados no Windows, no macOS e no Ubuntu Desktop. Pelo navegador ou celular, você pode abrir sessões, enviar tarefas, responder a pedidos de aprovação e acompanhar o progresso em tempo real. A execução acontece no computador de destino. Há clientes para web, iOS, Android e HarmonyOS NEXT.

[Instalação rápida](#local-start) · [Instalar pelo código-fonte](README.md#quick-start-from-source) · [Atualizações](README.md#how-updates-work) · [Comandos de instalação por cenário (em inglês)](README.md#install-the-hub-or-worker)

<a id="local-start"></a>

## Iniciar o Hub e o Worker no mesmo computador

Escolha o pacote de inicialização na [página de downloads da versão beta](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta). Substitua `BUILD` pelo número da compilação e confira o arquivo com o `SHA256SUMS-BUILD.txt` da mesma compilação. Se já tiver um Hub, use um cliente para se conectar ou abra “Dispositivos → Adicionar computador” para adicionar apenas o Worker.

**Windows**. Como usuário comum, clique duas vezes em `AgentTether-Start-BUILD.cmd`. O inicializador seleciona x64 ou ARM64, baixa e verifica o pacote e abre o console. Entre na conta e cole no inicializador o comando de uso único de “Dispositivos → Adicionar computador” para parear o Worker. Mantenha a janela do Hub aberta. Os dados ficam em `%LOCALAPPDATA%\AgentTetherQuickStart\data`. Não é preciso instalar Git, Docker ou WSL.

**macOS**. Extraia todo o conteúdo de `AgentTether-Start-macOS-BUILD.zip` e clique duas vezes em `Start.command`. Funciona em Macs com chip da Apple ou Intel sem Docker. O pareamento do Worker é automático e o sistema pode solicitar acesso às Chaves. A versão beta ainda não foi autenticada pela Apple e o macOS pode bloquear a execução. Os dados ficam em `~/Library/Application Support/AgentTetherQuickStart`.

**Ubuntu Desktop**. Baixe o DEB para sua arquitetura (amd64 ou arm64) e execute o comando abaixo na pasta de downloads.

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

Entre no ambiente gráfico como usuário comum, desbloqueie o chaveiro do GNOME e abra **AgentTether Local** no menu de aplicativos. O pareamento do Worker é automático. Os dados ficam em `~/.local/share/AgentTetherQuickStart`. O pacote não instala serviços do sistema. Em servidores sem ambiente gráfico, use o [Hub nativo](README.md#native-single-hub).

Só é possível acessar `https://localhost:19443` neste computador. Entre com o token de administrador do arquivo `hub.env` no caminho indicado pelo terminal. O certificado da autoridade local fica em `admin-tls/root.crt`. No macOS e no Ubuntu, mantenha o terminal aberto. Pressione Ctrl+C para parar os dois processos. Os dados são preservados ao reiniciar e o compartilhamento de sessões fica desativado por padrão.

## Responder às perguntas do Codex

No celular ou computador, abra **Approvals** ou selecione **View question** na conversa original. Escolha uma opção ou digite sua resposta e selecione **Submit answer** para cada pergunta. O Worker verifica se a conversa permite respostas remotas e se a pergunta continua pendente. A resposta vai apenas para o turno original, sem iniciar outro turno nem aprovar comandos.

## Responder às perguntas do Claude Code

Atualize o Hub e o Worker e toque em **View question** no celular. As tarefas iniciadas pelo AgentTether permitem responder diretamente. Para receber respostas no turno original de um terminal que você abrir manualmente, configure `claude-hooks` seguindo o [guia técnico](README.md#answer-claude-code-questions).

Se aparecer **Takeover required**, escolha a resposta e toque em **Review answer**. Só ao tocar em **Confirm takeover and send** o Worker encerra o processo local do Claude Code e envia a resposta como uma nova mensagem na mesma sessão. Essa opção está disponível para terminais interativos do macOS e sessões do Claude em segundo plano que o Worker puder verificar. Se aparecer **View only**, responda no terminal original.

## Codex Skills

No celular ou computador, abra **设置 → 技能与同步 → 同步目录** para criar uma pasta em `~/AgentTetherSkills`, pausar, retomar ou sincronizar agora. Para pastas existentes, use o [comando local](README.md#sync-codex-skills-across-workers). Veja arquivos de texto em **技能库**. Restaurar em **历史版本** no Hub principal cria uma versão de toda a biblioteca compartilhada. Alterações e exclusões se propagam entre espaços para todos os computadores com sincronização ativa. Selecione **设置目录** ou **更改目录** no cartão de cada computador. A troca de pasta preserva os arquivos anteriores e o estado de pausa.

No macOS, ao configurar a sincronização, o link compartilhado do Codex oculta as pastas de Skills que têm o mesmo nome de uma instalação local. As Skills locais são preservadas e toda a pasta configurada continua sendo sincronizada.

## Console de desktop para Windows

Extraia `AgentTether-Windows-BUILD.zip` na pasta de sua preferência. Abra `AgentTether.exe` em computadores Intel ou AMD x64 e `AgentTether-arm64.exe` em computadores ARM64. Mantenha `hub-url.txt` ao lado do executável e informe nele o endereço HTTPS do Hub. Após entrar, selecione o nome do espaço no canto superior direito para alternar ou gerenciar espaços. Preserve `hub-url.txt` nas atualizações. [Como gerar o pacote (em inglês)](README.md#windows-desktop-console)

Em Settings → Pair the desktop app, selecione o endereço exibido no Windows, gere o link de uso único e copie-o. Se houver um endereço público, ele será selecionado por padrão. A senha só funciona no endereço de administração.

## Escolha a forma de acesso

| Modo | Quando usar | Onde os dados ficam |
| --- | --- | --- |
| Hub local ou na LAN | Os dispositivos alcançam o Hub pela rede privada | No Hub local |
| Tailscale Serve | Clientes e Workers fazem parte da mesma tailnet | No mesmo Hub |
| Tailscale Funnel | Você quer um endereço público para o navegador do celular | No mesmo Hub |
| HTTPS direto em IP público | O computador público também executa o Hub e cuida das sessões | No Hub do computador público |
| Retransmissor auto-hospedado | Um computador público encaminha as conexões para o Hub privado | No Hub privado |
| Proxy HTTPS próprio | Você já opera TLS e encaminhamento de WebSocket | No Hub atrás do proxy |
| Alta disponibilidade com dois Hubs | Um local precisa atender aos Workers acessíveis após a parada do outro | Histórico sincronizado no SQLite de cada Hub |

**Alta disponibilidade** descreve as falhas que uma implantação consegue tolerar. Um **cluster** reúne nós coordenados. Várias entradas para o mesmo Hub oferecem redundância de acesso. Dois Hubs em alta disponibilidade precisam replicar o estado e assumir o serviço em caso de falha. Quando a máquina pública roda o Hub, ela é um **Hub auto-hospedado**. Quando apenas encaminha conexões para um Hub em outro lugar, ela é um **retransmissor auto-hospedado**.

## Opções de instalação e portas locais

O ZIP de instalação inclui um [Hub nativo](README.md#native-single-hub) para Windows, Linux e macOS. Use `AGENTTETHER_LISTEN` para definir o endereço e a porta de escuta local. No Hub primário nativo do Windows, `-ProxyPort` define a porta HTTP local e `-AdminPort` a porta de administração. [Portas locais do Docker e exemplos de proxy reverso](README.md#choose-local-service-ports)

As etapas a seguir usam Docker.

Execute na raiz do repositório. Você precisa de Bash, OpenSSL, curl, Docker e Docker Compose v2.24.4 ou superior. No Windows, use Bash no WSL com a integração do Docker Desktop ativada. O script cria um projeto separado no Compose e mostra a URL privada, o certificado da CA e o caminho do arquivo com o token de administrador.

### Hub local ou na LAN

```sh
./scripts/self-host.sh local
```

A URL privada padrão é `https://localhost:8443`. No seu dispositivo de administração, confie no certificado da CA gerado e entre com o token do arquivo. Use **设备 → 添加电脑** para parear um Worker. Para acessar uma implantação nova pela LAN, indique o IPv4 privado do computador que hospeda o Hub.

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./scripts/self-host.sh local
```

Mantenha a URL privada usada no pareamento do Worker. Executar o mesmo comando novamente reutiliza os dados, o token e os certificados.

### HTTPS direto em IP público

Aponte o DNS do endereço do celular para o IP público do Hub e deixe chegar conexões externas às portas TCP 80 e 443. Em um roteador com NAT, encaminhe as duas portas para o computador que roda o Hub. Registros apenas de DNS permitem a conexão direta. O Caddy obtém e renova os certificados públicos.

```sh
./scripts/self-host.sh public phone.example.com
```

Para Workers de outras redes, acrescente um domínio próprio de acesso autenticado, com o mesmo IP público.

```sh
./scripts/self-host.sh public phone.example.com worker.example.com
```

No console privado, gere um QR em **设置 → 连接手机 → 外网手机浏览器** e escaneie com o celular. Os Workers são pareados por convite. O acesso móvel, a interface Worker e o console privado usam entradas separadas. Depois que o DNS e o certificado estiverem prontos, teste a URL móvel a partir de outra rede.

### Retransmissor auto-hospedado

Aponte `phone.example.com` para o IP do gateway público, libere TCP 80 e 443 e execute no gateway.

```sh
./scripts/self-host.sh relay phone.example.com
```

Transfira o arquivo `relay.invite` de forma privada para a máquina do Hub privado. Ele contém o token do retransmissor. Execute nessa máquina:

```sh
./scripts/self-host.sh connect /path/to/relay.invite
```

O conector do Hub privado abre uma conexão de saída WSS na porta 443 do gateway. O gateway encaminha a web móvel e a conexão em tempo real para o Hub. A administração e os Workers continuam na rede privada. Para um Hub existente, use o projeto e o volume originais com [o guia para conectar o retransmissor](README.md#relay-phone-traffic-to-a-private-hub).

## Tailscale e HTTPS próprio

- **Serve**. Na [configuração manual do Hub](README.md#start-the-hub), defina `AGENTTETHER_PUBLIC_URL` como `https://<nó>.<tailnet>.ts.net`. Ative HTTPS na tailnet e execute `tailscale serve --bg http://127.0.0.1:8080` no host. [Documentação oficial](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel**. Siga [o procedimento de publicação](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel) para adicionar o nó à tailnet e ligar um endereço `.ts.net` dedicado ao socket da web móvel. Gere o QR no console privado.
- **HTTPS próprio**. Use [a configuração manual](README.md#start-the-hub), mantendo um backend HTTP no loopback e um proxy TLS que encaminhe upgrades para WebSocket.

## Celular e Workers

- Navegadores e HarmonyOS NEXT podem usar a web móvel pública. Os aplicativos nativos iOS e Android fazem o pareamento pelo Hub privado. [Conectar o celular](README.md#open-the-control-console)
- Siga [o guia de pareamento](README.md#pair-and-authorize-a-computer) e instale o Worker na conta de usuário com acesso aos projetos.
- O Hub pode distribuir [atualizações assinadas do Worker](README.md#manage-signed-worker-updates). O [manual completo em inglês](README.md) também explica sessões, aprovações, notificações e verificações.

**Modelo por tarefa.** Atualize o Hub e o Worker. Ao criar uma tarefa ou enviá-la de uma conversa, escolha o computador e o agente. Em **Model**, abra **Agent default** e selecione um modelo disponível. Com o Codex, você também pode escolher o nível de raciocínio. Toque em **Apply settings** para aplicar a seleção somente a essa tarefa. Ao trocar de computador ou agente, a seleção volta ao padrão. [Guia de tarefas](README.md#dispatch-an-agent-task)

## Fluxos com vários bots

Atualize os Hubs e Workers. No celular ou desktop, abra a orquestração de tarefas e mapeie os projetos Git com o mesmo commit base. Escolha um modelo de fluxo e um ou mais bots por etapa. Os computadores podem trabalhar em paralelo e cada Worker executa uma tarefa por vez. Salve a equipe, as instruções por função e os padrões do projeto. A escolha do modelo segue a ordem de tarefa, bot, projeto e agente. Confira o plano antes de iniciar. Defeitos de código confirmados permitem de 0 a 3 revisões automáticas antes da aprovação manual. A cada correção, a revisão e os testes são refeitos no novo commit. O Worker interrompe o fluxo se um relatório de aprovação ou defeito omitir o hash completo de HEAD ou indicar outro commit. Veja o [guia completo](README.md#multi-bot-workflows).

## Alta disponibilidade com dois Hubs

Cada Hub guarda seu próprio banco SQLite. Os dois sincronizam sessões, anexos, tarefas e confirmações. Se o novo Hub ficar offline, o Hub existente atende aos Workers que conseguirem se conectar.

Os Hubs sincronizam os Workers já cadastrados. Para um novo Worker, gere o convite no Hub que você escolher. [Etapas de instalação](README.md#dual-hub-high-availability)
