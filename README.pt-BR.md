# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · **Português (Brasil)** · [MIT](LICENSE)

O AgentTether conecta um Hub auto-hospedado a Workers instalados no Windows, no macOS e no Ubuntu Desktop. Pelo navegador ou celular, você pode abrir sessões, enviar tarefas, responder a pedidos de aprovação e acompanhar o progresso em tempo real. A execução acontece no computador de destino. Há clientes para web, iOS, Android e HarmonyOS NEXT.

[Instalação rápida](#local-start) · [Instalar pelo código-fonte](README.md#quick-start-from-source) · [Atualizações](README.md#how-updates-work) · [Comandos de instalação por cenário (em inglês)](README.md#install-the-hub-or-worker)

<a id="local-start"></a>

## Iniciar o Hub e o Worker no mesmo computador

Por padrão, cada novo Worker pareado sincroniza as sessões locais anteriores e novas do agente. Por padrão, apenas o proprietário do Hub pode vê-las. Nas configurações de compartilhamento, conceda separadamente as permissões de visualização, controle e aprovação de tarefas locais. As duas últimas exigem a primeira. Se você selecionar projetos, só aparecerão sessões com o ID de projeto correspondente. Para desativar a sincronização, desmarque a opção em **Dispositivos → Adicionar computador** ou use `-observe-agents=false` com `install` ou `pair`.

Escolha o pacote de inicialização na [página de downloads da versão beta](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta). Substitua `BUILD` pelo número da compilação e confira o arquivo com o `SHA256SUMS-BUILD.txt` da mesma compilação. Se já tiver um Hub, use um cliente para se conectar ou abra “Dispositivos → Adicionar computador” para adicionar apenas o Worker.

**Windows**. Como usuário comum, clique duas vezes em `AgentTether-Start-BUILD.cmd`. O inicializador seleciona x64 ou ARM64, baixa e verifica o pacote e abre o console. Entre na conta e cole no inicializador o comando de uso único de “Dispositivos → Adicionar computador” para parear o Worker. Mantenha a janela do Hub aberta. Os dados ficam em `%LOCALAPPDATA%\AgentTetherQuickStart\data`. Não é preciso instalar Git, Docker ou WSL.

**macOS**. Extraia todo o conteúdo de `AgentTether-Start-macOS-BUILD.zip` e clique duas vezes em `Start.command`. Funciona em Macs com chip da Apple ou Intel sem Docker. O pareamento do Worker é automático e o sistema pode solicitar acesso às Chaves. A versão beta ainda não foi autenticada pela Apple e o macOS pode bloquear a execução. Os dados ficam em `~/Library/Application Support/AgentTetherQuickStart`.

**Ubuntu Desktop**. Baixe o DEB para sua arquitetura (amd64 ou arm64) e execute o comando abaixo na pasta de downloads.

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

Entre no ambiente gráfico como usuário comum, desbloqueie o chaveiro do GNOME e abra **AgentTether Local** no menu de aplicativos. O pareamento do Worker é automático. Os dados ficam em `~/.local/share/AgentTetherQuickStart`. O pacote não instala serviços do sistema. Em servidores sem ambiente gráfico, use o [Hub nativo](README.md#native-single-hub).

Só é possível acessar `https://localhost:19443` neste computador. Entre com o token de administrador do arquivo `hub.env` no caminho indicado pelo terminal. O certificado da autoridade local fica em `admin-tls/root.crt`. No macOS e no Ubuntu, mantenha o terminal aberto. Pressione Ctrl+C para parar os dois processos. Os dados são preservados ao reiniciar.

## Responder às perguntas do Codex

No celular ou computador, abra **Approvals** ou selecione **View question** na conversa original. Escolha uma opção ou digite sua resposta e selecione **Submit answer** para cada pergunta. O Worker verifica se a conversa permite respostas remotas e se a pergunta continua pendente. A resposta vai apenas para o turno original, sem iniciar outro turno nem aprovar comandos.

Você também pode responder no cartão da conversa original. A pergunta aparece como respondida quando o Codex confirma o recebimento.

Se não for possível acessar o turno original e houver confirmação de que a resposta não foi enviada, você pode revisá-la e colocá-la na fila. O sistema espera até 15 minutos pelo fim do turno para enviar uma mensagem comum na mesma conversa. Se o turno já terminou, preencha o campo vazio pelo cartão e envie a resposta manualmente.

## Responder às perguntas do Claude Code

Atualize o Hub e o Worker e toque em **View question** no celular. As tarefas iniciadas pelo AgentTether permitem responder diretamente. Para receber respostas no turno original de um terminal que você abrir manualmente, configure `claude-hooks` seguindo o [guia técnico](README.md#answer-claude-code-questions).

Se aparecer **Takeover required**, escolha a resposta e toque em **Review answer**. Só ao tocar em **Confirm takeover and send** o Worker encerra o processo local do Claude Code e envia a resposta como uma nova mensagem na mesma sessão. Essa opção está disponível para terminais interativos do macOS e sessões do Claude em segundo plano que o Worker puder verificar. Se aparecer **View only**, responda no terminal original.

## Codex Skills

Atualize os dois Hubs e todos os Workers. No celular ou computador, abra **设置 → 技能中心 → Worker 管理**. Escolha **设置目录** ou **对比与设置** e informe o caminho absoluto de cada máquina. **对比目录** lê apenas nomes e resumos dos arquivos. Um Worker sem configuração não procura Skills por conta própria.

Selecione os agentes, as Skills locais para enviar, as do Hub para baixar e as idênticas para reutilizar. Em caso de diferença, a versão local tem prioridade por padrão. Confira os dados privados antes de confirmar. As novas atribuições passam a sincronizar nos dois sentidos. Arquivos e links simbólicos originais são preservados. **管理安装** mostra onde fica a cópia independente. Ajuste atribuições e modos em **共享技能库** e restaure versões em **版本历史**. [Guia completo](README.md#sync-codex-skills-across-workers)

## Vários Hubs e acesso compartilhado

Ao parear um celular ou computador, selecione o proprietário do Hub ou um membro já cadastrado. O código do proprietário concede acesso total e só deve ser usado nos dispositivos dele. Um novo código de membro substitui o convite pendente dessa pessoa. Confira o nome antes de confirmar. Em sessões de login, veja quem usa cada dispositivo e desconecte apenas o que desejar.

Proprietários e membros podem trocar de Hub em **Configurações → Mudar para outro Hub**. No Windows, use **Gerenciar Hubs salvos** para adicionar ou renomear conexões. O primário e o reserva aparecem juntos quando o pareamento é confirmado e usam a mesma conta. O proprietário e o membro compartilhado mantêm acessos separados. No navegador, use nomes de host distintos para Hubs independentes. Atualize os dois nós e o Worker. No Hub primário, convide pessoas de confiança para todo o Hub ou para Workers específicos e configure projetos, tarefas, Git e Skills. O convite vale por dez minutos e permite um uso. Cada membro só precisa do cliente. Os logins e pareamentos existentes são mantidos.

Em um Hub pareado, alternar entre as conexões principal e reserva só muda o endereço. Ao mudar para outro Hub, você vê os computadores e as sessões desse Hub.

Membros e proprietários usam o mesmo formulário para atribuir tarefas. O sistema seleciona um computador disponível e mostra os projetos, agentes, modelos e opções do Git autorizados. Você pode buscar projetos pelo nome.

O proprietário vê todas as conversas do Hub e as estatísticas por membro e pode filtrar por autor. Por padrão, cada membro vê apenas suas tarefas nos projetos autorizados. Ver, controlar e aprovar tarefas de outras pessoas exige permissões separadas. Espaços pessoais e arquivamento só alteram a visualização do próprio membro. É possível pesquisar o histórico e conferir as alterações na cópia de cada tarefa. Após atualizar o Hub e o Worker, as perguntas seguintes retomam a sessão de Codex ou Claude Code no diretório original e preservam as alterações preparadas, as pendentes e os arquivos não rastreados. Não há pull, commit, push ou criação de PR automáticos. Em tarefas antigas sem histórico nativo, a primeira pergunta pode usar trechos da conversa. Se o diretório estiver ausente, a execução para.

Cada tarefa usa uma cópia separada do Git. Por padrão, usa as credenciais do Worker e o nome e e-mail do membro confirmados pelo proprietário. Atualize o Hub e o Worker e conceda «Reuse this computer’s agent» apenas a membros de confiança. Eles podem usar a sessão do Codex no computador sem outra chave de API e o uso conta para o limite dessa conta. O Worker verifica a permissão do computador e do turno antes de iniciar ou renovar a sessão. O arquivo de login e o token de renovação não são copiados para a pasta da tarefa nem para o Hub. É preciso uma versão do Codex com suporte a login externo. Uma chave de API do Codex já configurada tem prioridade. O Claude Code mantém as configurações do provedor. O reserva recusa o acesso se não puder confirmar a autorização com o primário. Pastas separadas na mesma conta do sistema não isolam código não confiável. Use uma conta restrita ou um Worker dedicado. [Mais detalhes](README.md#hub-sharing)

## Ferramentas de sessão no celular

Atualize o Hub, o Worker e o cliente juntos. Toque e segure uma sessão recente ou abra «⋯» para fixar, favoritar, definir um apelido, ocultar ou marcar como não lida neste dispositivo. Pesquise mensagens antigas, cite um trecho ou use `/` para escolher instruções globais, do projeto ou Skills do computador. A fila aceita até 30 instruções de texto que podem ser reordenadas, editadas ou combinadas. Inicie a fila e mantenha este Hub em primeiro plano. O envio avança após o sucesso do turno anterior e pausa com edição, falha ou confirmação incerta. Envie anexos diretamente.

No iOS e Android, **Configurações → Sessões de vários Hubs** reúne sessões recentes e aprovações dos Hubs conectados. Cada par principal e reserva aparece uma vez por conta. O navegador mantém um login por site. Você pode escolher categorias de notificações, silenciar sessões e consultar a última cota informada pelo Codex.

O proprietário do Hub pode pesquisar arquivos por nome em projetos cadastrados que aceitam tarefas, abrir ou baixar textos e imagens compatíveis de até 1 MiB e mencionar caminhos com `@`. O terminal independente vem desativado. Ao ativá-lo, o proprietário recebe as permissões da conta do Worker no sistema, inclusive fora do projeto. A prévia usa Chromium ou Chrome e só permite GET no caminho local compartilhado. Você pode interagir com a página e adicionar uma captura anotada ao rascunho em PNG.

Execute no Worker apenas os comandos necessários. Substitua `repo` e a URL. No Windows use `agenttether-worker.exe`. Omita `-enable` para desativar o terminal. Adicione `-disable` ao segundo comando para cancelar o compartilhamento da página.

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

[Referência técnica](README.md#phone-session-tools)

## Console de desktop para Windows

No Windows, clique no nome do Hub ao lado de AgentTether ou pressione **Ctrl+Shift+H**. A lista mostra nomes, contas e endereços completos. O aplicativo reabre o último Hub e mantém o endereço de `hub-url.txt`. Adicione ou renomeie Hubs em **Configurações → Gerenciar Hubs salvos**. Se a página não carregar, pressione **Alt+Espaço** e escolha **切换到其他 Hub**.

Extraia `AgentTether-Windows-BUILD.zip` na pasta de sua preferência. Abra `AgentTether.exe` em computadores Intel ou AMD x64 e `AgentTether-arm64.exe` em computadores ARM64. Mantenha `hub-url.txt` ao lado do executável e informe nele o endereço HTTPS do Hub. Após entrar, selecione o nome do espaço no canto superior direito para alternar ou gerenciar espaços. Preserve `hub-url.txt` nas atualizações. [Como gerar o pacote (em inglês)](README.md#windows-desktop-console)

O proprietário e os membros podem atualizar o cliente Windows em **Configurações → Aplicativo para desktop**. Se não houver um canal configurado, baixe o pacote do Hub, feche o aplicativo e substitua apenas o executável. Mantenha `hub-url.txt` e o certificado. [Publicação automática no Hub](README.md#rolling-beta)

Se a instalação ou a reinicialização falhar, baixe a ferramenta de reparo em **Configurações → Aplicativo para desktop**. Feche todas as janelas do aplicativo, execute `AgentTether-Upgrade.exe` e selecione o programa original. Se a ferramenta estiver indisponível, extraia o ZIP e substitua apenas o executável correspondente. Mantenha `hub-url.txt` e o certificado, se houver.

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
- Nos ajustes do app para HarmonyOS NEXT, alterne entre Hubs pessoais e compartilhados salvos no celular e confira a versão do app (a partir de 1.0.0) e a da interface do Hub atual (a partir de OTA 1). O app verifica a interface ao abrir, ao voltar ao primeiro plano e ao buscar atualizações. A atualização é automática e aguarda a conclusão de rascunhos e gravações. O HAP continua sendo atualizado pelo canal de instalação. Talvez seja preciso entrar novamente. Voltar na tela inicial envia o app para segundo plano.
- Siga [o guia de pareamento](README.md#pair-and-authorize-a-computer) e instale o Worker na conta de usuário com acesso aos projetos.
- O Hub pode distribuir [atualizações assinadas do Worker](README.md#manage-signed-worker-updates). O [manual completo em inglês](README.md) também explica sessões, aprovações, notificações e verificações.

**Modelo por tarefa.** Atualize o Hub e o Worker. Ao criar uma tarefa ou enviá-la de uma conversa, escolha o computador e o agente. Em **Model**, abra **Agent default** e selecione um modelo disponível. Com o Codex, você também pode escolher o nível de raciocínio. Toque em **Apply settings** para aplicar a seleção somente a essa tarefa. Ao trocar de computador ou agente, a seleção volta ao padrão. [Guia de tarefas](README.md#dispatch-an-agent-task)

## Fluxos com vários bots

Em **Configurações → Gerenciar bots** ou **Nova tarefa → Gerenciar bots**, o proprietário cria ou duplica bots e configura computador, agente, função, instruções, memória e os nomes das pastas das habilidades necessárias. A permissão de usar bots permite seleção manual ou automática. Para delegar subtarefas também é preciso permitir a orquestração. As habilidades locais são carregadas conforme as permissões do membro e do computador. Se faltar uma habilidade obrigatória ou autorização, o bot não inicia. Tarefas comuns, repasses entre bots e perguntas de acompanhamento usam a mesma permissão de reutilização por computador. Os bots não precisam de chaves de API individuais.

Defina o bot de cada função no computador e ajuste funções específicas por projeto. Escolha atribuição automática, confirmação ou o agente atual. Ao solicitar uma revisão de requisitos ou colar um link de PR, confira o bot sugerido e altere a escolha só para essa tarefa. O agente e as habilidades no computador decidem quando delegar. O resultado volta para a tarefa original.

Atualize os Hubs e Workers. No celular ou desktop, abra **Configurações → Fluxos entre computadores** e mapeie os projetos Git com o mesmo commit base. Escolha um modelo de fluxo e um ou mais bots por etapa. Os computadores podem trabalhar em paralelo e cada Worker executa uma tarefa por vez. Salve a equipe, as instruções por função e os padrões do projeto. A escolha do modelo segue a ordem de tarefa, bot, projeto e agente. Confira o plano antes de iniciar. Defeitos de código confirmados permitem de 0 a 3 revisões automáticas antes da aprovação manual. A cada correção, a revisão e os testes são refeitos no novo commit. O Worker interrompe o fluxo se um relatório de aprovação ou defeito omitir o hash completo de HEAD ou indicar outro commit. Veja o [guia completo](README.md#multi-bot-workflows).

## Alta disponibilidade com dois Hubs

Cada Hub guarda seu próprio banco SQLite. Os dois sincronizam sessões, anexos, tarefas e confirmações. Se o novo Hub ficar offline, o Hub existente atende aos Workers que conseguirem se conectar.

Se o Hub principal nativo do Windows já estiver instalado, execute `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive` como administrador na pasta do pacote de dois Hubs descompactado. O Hub principal para por alguns instantes para mover apenas o banco de dados SQLite para Program Files na unidade local do sistema com NTFS. O programa, as configurações e os logs ficam no mesmo local. As próximas atualizações usam o banco indicado por `AGENTTETHER_DB` em `hub.env` e guardam a cópia anterior para restauração.

Os Hubs sincronizam os Workers já cadastrados. Para um novo Worker, gere o convite no Hub que você escolher. [Etapas de instalação](README.md#dual-hub-high-availability)
