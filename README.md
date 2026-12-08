# Dockpilot

Painel, CI/CD e servidor MCP para Docker em organizações. Do `git push` ao container no ar com HTTPS (build, testes, scan de CVEs, deploy sem downtime, rollback e previews por pull request) e a operação depois: logs, diagnóstico, segurança e auditoria. Roda no host, fala com o socket ou com `ssh://`, e não precisa de um Portainer no meio.

O módulo Go é `dockerpilot`. O binário do painel é `dockerpilot` e o do MCP é `dockerpilot-mcp`. Variáveis `DOCKERPILOT_*` são as oficiais. `DOCKPANEL_*` continua valendo quando a nova não está definida, e o header `X-Dockpanel-Host` ainda é aceito ao lado de `X-Dockerpilot-Host`.

## CI/CD: do push ao ar

Conecte um repositório (ou uma imagem) e o Dockpilot faz o resto: checkout, build, testes, scan de CVEs, deploy com healthcheck, domínio com HTTPS e rollback. Tudo fica em **Entrega → Apps** e **Entrega → Deploys**, com o log de cada execução ao vivo.

```
git push ─────► webhook (HMAC) ─┐
CI externo ───► deploy hook ────┼─► fila da app ─► checkout ─► build ─► testes ─► scan ─► pré-deploy ─► deploy ─► healthcheck ─► no ar ─► guarda
painel, MCP ──► deploy ─────────┘                                                                                    │ falhou               │ caiu
                                                                                                                     └─► fica a anterior    └─► volta a anterior
```

### Primeiros passos

1. **Proxy de borda.** No fim da página *Apps*, instale o proxy no host: Traefik v3.6 nas portas 80 e 443, com certificados Let's Encrypt. Ele lê o Docker por um socket proxy somente leitura, nunca pelo socket direto.
2. **Nova app.** Informe o repositório (URL, branch, pasta em monorepos e, se for privado, um token ou uma deploy key SSH) ou uma imagem pronta. *Detectar a stack* lê o repositório e sugere o tipo de build, a porta e os comandos.
3. **Configuração.** Domínios, porta, healthcheck, variáveis, CPU e memória, volumes, estratégia de deploy, o comando pré-deploy (migrações) e a proteção de acesso (senha e IPs liberados).
4. **Integração.** Cole a URL e o segredo do webhook no provedor, ou gere um token de deploy para o seu CI. A tela traz o passo a passo de cada provedor e os snippets prontos.
5. **Primeiro deploy.** Um clique. Daí em diante, cada push na branch publica sozinho, se o deploy automático estiver ligado.

### Como cada app é construída

| Tipo | O que acontece |
|---|---|
| `auto` | Usa o `Dockerfile` do repositório; sem ele, gera um para Node.js, Go, Python ou site estático |
| `dockerfile` | `docker build` com BuildKit: cache, multi-stage, `target` e build args |
| `compose` | `docker compose` do repositório, com um serviço recebendo o domínio e a checagem de segurança descrita abaixo |
| `image` | Puxa uma imagem pronta e fixa o digest. O CI publica a imagem e chama o deploy hook com a tag nova |

Depois do build vêm o comando de testes (opcional, roda na imagem nova sem rede) e o scan com Trivy: `report` só mostra, enquanto `high` ou `critical` barram a release.

### Deploy, healthcheck e rollback

- `rolling` (padrão): o container novo sobe ao lado do antigo, e o antigo só sai quando o novo está saudável. Sem downtime.
- `recreate` (padrão para apps com volume ou porta publicada no host): o antigo para antes; se o novo falha, o antigo volta.
- **Comando pré-deploy:** para migrações e afins. Depois do build e antes de mexer no tráfego, o comando roda num container descartável da imagem nova, com as variáveis, os segredos, os volumes e os limites da app, mais `DOCKPILOT_PHASE=predeploy`.
  - Se ele sair com erro, nada é trocado: a versão no ar continua e o deploy fica vermelho com a saída do comando no log.
  - Rollbacks não rodam o comando de novo, porque a versão antiga já passou por ele.
  - Previews nunca o rodam, porque usam as variáveis da produção.
  - Escreva migrações que a versão anterior aguente: ela segue atendendo enquanto o comando roda, e continua no ar se algo falhar depois dele.
- Healthcheck: vale o `HEALTHCHECK` da imagem. Sem ele, o Dockpilot testa a porta do app (e o caminho de healthcheck, se houver) de dentro do container, com wget ou curl, ou pela rede das apps. Sem porta, o container precisa ficar 10 s de pé sem reiniciar. Crash, OOM e restart reprovam a release na hora.
- Se o healthcheck falha, a release anterior continua no ar, as últimas linhas do container novo vão para o log e o deploy fica vermelho com o motivo.
- **Guarda pós-deploy:** o healthcheck cobre só os primeiros segundos. Durante 2 minutos depois de cada deploy (1 a 30 minutos, ou desligada, em *Configuração*), o Dockpilot vigia o container novo. Se ele estourar a memória, reiniciar duas vezes ou ficar `unhealthy`, a release anterior volta sozinha por um rollback comum. A execução derrubada fica marcada com o motivo e o alerta sai como crítico. A guarda não vale para previews, apps compose e os próprios rollbacks (assim duas releases ruins não ficam se revezando) e não age se um deploy mais novo já estiver na fila.
- Cada release guarda o commit e o digest da imagem. *Voltar para esta* (ou `rollback_app` no MCP) republica a mesma imagem e, se ela já tiver sido apagada, reconstrói o mesmo commit. As `keepImages` imagens mais novas (padrão 5) ficam no host.
- Cada app tem a sua fila, então pushes seguidos não se atropelam, e há um limite global de builds simultâneos (`DOCKERPILOT_CICD_WORKERS`). Qualquer execução pode ser cancelada.
- Deploy publicado ou com falha gera alerta no Telegram ou Discord já configurados. Com `DOCKERPILOT_PUBLIC_URL`, o alerta traz o link do log.

### Aplicar a configuração sem build

Variáveis, domínios, porta, limites, volumes, a proteção de acesso e o domínio dos previews entram no container quando ele é criado. Se algum deles muda depois da release no ar, a app mostra o aviso *A configuração mudou* com o botão *Aplicar agora* (ou `apply_config` no MCP). O que acontece:

- Sobe um container novo da mesma imagem com a configuração de agora: primeiro em produção, depois em cada preview. Cada um vira uma execução no histórico.
- Passa pelo mesmo healthcheck de um deploy. Se falhar, o container anterior continua no ar.
- Não há build, testes, scan nem comando pré-deploy, porque a versão é a mesma.
- Apps compose aplicam a configuração no próximo deploy.

O que só orienta o pipeline não dispara o aviso: imagens guardadas, guarda pós-deploy, comando pré-deploy, estratégia e monitor.

### Promoção entre ambientes

Faça o build uma vez e publique os mesmos bytes em produção. Crie, por exemplo, `web-staging` e `web` com o mesmo repositório (ou a mesma imagem). Há três caminhos:

- Em *Deploys*, *Promover…* leva uma release publicada para a outra app.
- Na *Visão geral*, *Promover de outra app…* traz para cá a release no ar da outra app.
- No MCP, `promote_app`. Sem `run`, promove a release no ar da origem.

Como funciona:

- **Mesma imagem, configuração do destino:** a imagem é a que passou por build, testes e scan na origem. No destino ela sobe com as variáveis, os domínios e os limites de lá. Antes roda o comando pré-deploy de lá, então as migrações usam as credenciais de produção. Depois vêm o healthcheck e a guarda pós-deploy.
- **Apps de build:** a imagem ganha o nome e os rótulos da app de destino, por um `FROM` de uma linha que não mexe nas camadas. Assim a limpeza e os rollbacks a tratam como release dela. Com as apps em hosts diferentes, o painel copia a imagem (`docker save` e `docker load`).
- **Apps de imagem:** puxam o digest exato que a origem publicou.
- **Regras:**
  - só releases publicadas com sucesso, nunca previews;
  - só entre apps do mesmo tipo e do mesmo repositório (ou repositório de imagem);
  - apps compose não são promovidas.
- **Histórico:** a execução mostra de onde veio (*de web-staging #12*) e conta como qualquer deploy: dá para voltar para ela ou dela.
- **Imagem apagada:** se a imagem da release já saiu do host de origem (lá ficam só as `keepImages` mais novas), promova uma release mais recente.

### Monitor de disponibilidade

O painel acessa cada app com domínio e release no ar a cada minuto (`DOCKERPILOT_CICD_MONITOR_SECONDS`), no caminho do healthcheck ou em `/`.

- **Quando a app cai:** contam como falha um 5xx, um 404, um timeout de 10 s e erro de DNS, conexão ou certificado. O 404 conta porque é o que o proxy responde quando nenhum container tem o domínio. Duas falhas seguidas marcam a app como fora do ar, e uma resposta boa a traz de volta. Redirecionamentos não são seguidos: um 301 conta como no ar.
- **Histórico:** a *Visão geral* da app mostra:
  - as últimas 24 h em barras de 5 minutos;
  - a porcentagem no ar e a latência;
  - as últimas 30 quedas, com duração e motivo;
  - os dias que faltam para o certificado HTTPS vencer.

  A lista de apps mostra a porcentagem e marca as que caíram. *Verificar agora* testa na hora.
- **Alertas:** saem pelos canais já configurados (Telegram, Discord):
  - quando a app cai;
  - quando ela volta, com quanto tempo ficou fora;
  - quando o certificado está a menos de 14 dias de vencer (crítico a menos de 3), no máximo uma vez por dia.

  Uma app que nunca respondeu (com o DNS ainda não apontado, por exemplo) aparece fora do ar, mas sem alerta nem queda registrada.
- **Apps protegidas:** com senha na app, o monitor manda a senha. Com lista de IPs, um 403 conta como no ar, com uma nota: o monitor só vê o proxy.
- **Desligar:** por app, em *Configuração* (*Vigiar a disponibilidade*), ou no painel inteiro com `DOCKERPILOT_CICD_MONITOR_SECONDS=off`. Apps paradas não são vigiadas.
- **MCP:** `app_status` traz o estado, a porcentagem, as últimas quedas e o certificado.

### Proteção de acesso

Em *Configuração*, *Proteção de acesso* fecha a app no proxy de borda, antes de a requisição chegar nela:

- **Senha:** o painel gera uma senha de 24 caracteres e o proxy a pede (HTTP Basic). Ela vale só nos previews (para mostrar um PR sem abrir para o mundo) ou na app e nos previews. O usuário é `dockpilot` ou o que você escolher.
- **IPs liberados:** até 20 endereços ou faixas CIDR, IPv4 ou IPv6. Os demais recebem 403, na app e nos previews. O IP conferido é o de quem conecta no proxy: atrás de um CDN ou balanceador, libere as faixas dele.
- **Ver e trocar:** a senha aparece em *Mostrar a senha* e muda em *Gerar outra senha*.
- **Quando vale:** ligar, mudar ou trocar a senha é configuração. Vale ao aplicar (*Aplicar agora*) ou no próximo deploy, e até lá a senha anterior continua abrindo a app.
- **Porta publicada:** ela não passa pelo proxy, então a proteção da app inteira, por senha ou por IP, recusa uma porta publicada no host.

### Previews por pull request

Com previews ligados e um domínio base, cada PR para a branch da app sobe em `pr-<número>.<domínio>` e sai do ar quando o PR fecha. PRs de forks ficam de fora por padrão, porque qualquer pessoa pode abrir um e o preview roda o código dela no seu servidor.

### Monorepos: caminhos observados

Em *Configuração*, abaixo de *Deploy automático a cada push*, liste os caminhos que importam para a app, um por linha, como no `.gitignore`:

```
apps/web/**
packages/ui/**
!**/*.md
```

- `*` fica dentro de uma pasta, `**` atravessa pastas e `?` vale por um caractere.
- Uma pasta vale para tudo o que está dentro dela, e um padrão sem `/` vale em qualquer nível.
- `!` exclui. O último padrão que casa decide, e uma lista só de exclusões inclui o resto.

Um push que não mexe em nenhum desses arquivos fica como *ignorado* nas *Entregas*, com o motivo. Um push que mexe mostra qual arquivo decidiu.

Quando o provedor não lista todos os arquivos, o deploy acontece por garantia. É o caso de:

- branch nova;
- push forçado;
- mais commits do que o webhook traz;
- commits com milhares de arquivos;
- Bitbucket, que não manda a lista.

Os caminhos valem só para pushes. Previews, deploys pelo painel, pelo MCP e pelo deploy hook sempre rodam. Apps de imagem fazem deploy pelo deploy hook e não usam caminhos.

### Tarefas agendadas

A aba *Tarefas* da app agenda comandos: limpeza, relatórios, backups. Cada execução:

- roda num container novo da imagem que está no ar;
- tem as variáveis, os segredos, os volumes e os limites da app, mais `DOCKPILOT_PHASE=job` e `DOCKPILOT_JOB=<nome>`;
- é removida quando termina.

Como funcionam:

- **Agendamento:** cron de 5 campos (minuto, hora, dia do mês, mês, dia da semana).
  - Aceita nomes (`JAN`, `MON`…), faixas, listas e passos, ou `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`.
  - Cada tarefa tem o seu fuso, como `America/Sao_Paulo`; vazio é UTC.
  - Na troca de horário de verão, um horário que se repete roda uma vez só, e um que não existe fica de fora.
- **Uma de cada vez:** se a execução anterior ainda está rodando na hora marcada, aquela vez é pulada e contada na execução em andamento.
- **Tempo máximo:** 10 minutos por padrão, de 30 s a 6 h. Passou disso, o container é parado e a execução conta como falha. Dá para cancelar pela tela.
- **Quando não dá para rodar:** sem release no ar, com a app parada ou com as variáveis trancadas, a tarefa não roda. O histórico mostra uma linha *pulada*, com o motivo e quantas vezes seguidas.
- **Histórico:** as últimas 100 execuções da app. Cada uma traz origem (agendada ou manual, e quem mandou), release, duração, código de saída e o log. *Rodar agora* vale também para tarefas pausadas.
- **Alertas:** a primeira falha gera um alerta crítico, com o link do log quando `DOCKERPILOT_PUBLIC_URL` está definido. A volta ao normal gera um aviso. Falhas seguidas não repetem o alerta.
- **Painel fora do ar:** uma tarefa atrasada até 5 minutos (máquina ocupada, por exemplo) ainda roda. Horários que passaram com o painel desligado não são repetidos, e uma execução interrompida por um reinício fica marcada como tal.
- **Limites:** até 20 tarefas por app e `DOCKERPILOT_CICD_JOB_WORKERS` execuções ao mesmo tempo no painel inteiro.
- **Compose:** apps compose não têm tarefas; rode o agendador como um serviço do próprio compose.

### Status no commit e comentário no PR

Ligue *Publicar o deploy no commit* na aba *Webhook e CI*. A partir daí:

- cada deploy aparece no commit como `dockpilot/<app>` (em andamento, publicado ou falhou), com o link da execução quando `DOCKERPILOT_PUBLIC_URL` está definido;
- cada PR com preview recebe um comentário com o endereço, editado a cada push e marcado como removido quando o PR fecha.

O token é a própria credencial do repositório, que precisa ser clonado por https:

| Provedor | O token precisa de |
|---|---|
| GitHub e GitHub Enterprise Server | fine-grained com *Commit statuses: write* e *Pull requests: write* (e *Contents: read* para clonar) |
| GitLab | escopo `api` (project access token com papel Developer) |
| Gitea, Forgejo, Codeberg | `write:repository` e `write:issue` |
| Bitbucket Cloud | app password ou access token com *Repositories: write* e *Pull requests: write* |

O provedor sai do endereço do repositório. Num Git próprio com outro nome, escolha o provedor na tela ou deixe o primeiro webhook defini-lo. Bitbucket Server e Data Center não são suportados.

### Entregas: por que meu push não fez deploy?

A aba *Webhook e CI* mostra as últimas 30 chamadas do webhook e do deploy hook. Cada uma traz a origem, a branch ou o PR, o commit, o resultado (deploy, preview, ignorado, recusado, erro), o motivo e a execução que criou.

Chamadas com assinatura errada também entram, o que ajuda a achar um segredo trocado no provedor. Elas ocupam no máximo 5 lugares e não guardam nada do corpo, porque não dá para saber quem as mandou.

### Webhooks

A URL é `https://<painel>/api/cicd/webhook/<id-da-app>`. O segredo `whsec_…` aparece uma vez, na criação; dá para gerar outro na aba *Webhook e CI*.

| Provedor | Onde configurar | Eventos |
|---|---|---|
| GitHub | Settings → Webhooks, `application/json`, campo *Secret* | push e pull requests |
| GitLab | Settings → Webhooks, campo *Secret token* | push e merge requests |
| Gitea, Forgejo, Gogs | Configurações → Webhooks, campo *Secret* | push e pull requests |
| Bitbucket Cloud | Repository settings → Webhooks, campo *Secret* | push e pull requests |

Push em outra branch, push de tag ou evento de outro repositório é ignorado. O motivo volta na resposta (aparece na tela de entregas do provedor) e fica nas *Entregas* da app.

### Deploy hook (para o seu CI)

Gere o token na aba *Webhook e CI*. O Dockpilot guarda só o hash dele.

```bash
curl -fsSN -X POST "https://painel.example.com/api/cicd/hook/<id-da-app>?wait=1" \
  -H "Authorization: Bearer $DOCKPILOT_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"commit\":\"$GITHUB_SHA\"}" | tee deploy.log
grep -q '^DOCKPILOT_STATUS=success' deploy.log
```

O corpo é opcional:

- `commit` publica exatamente esse commit da branch.
- `image` publica outra tag da mesma imagem (apps `image`).
- `message` aparece no histórico.

Sem `?wait=1`, a resposta é `{"runId": …}` na hora. Com ele, o log chega em texto enquanto o deploy roda e termina com `DOCKPILOT_URL=`, `DOCKPILOT_ERROR=` (se houver) e `DOCKPILOT_STATUS=success|failed|cancelled`, para o job falhar junto com o deploy. A aba traz o mesmo exemplo para GitHub Actions e GitLab CI.

### MCP

O CI/CD tem 9 ferramentas MCP:

- `list_apps`, `app_status` (com as últimas entregas do webhook, as execuções das tarefas e o monitor de disponibilidade), `list_runs`, `run_logs`
- `deploy_app`, com `wait_seconds` para esperar o resultado
- `rollback_app`; sem `run`, volta para a release anterior
- `promote_app`: publica numa app a release de outra (staging → produção) sem build; sem `run`, a release no ar da origem
- `apply_config`: aplica a configuração atual sem build, em produção e nos previews
- `cancel_run`

Os pedidos de escrita entram na fila do painel, por isso o `dockerpilot-mcp` precisa enxergar o mesmo `DOCKERPILOT_DATA_DIR`. Chaves com escopo de stack só veem e operam a app de mesmo nome, e só no host do escopo. Numa promoção, as duas apps precisam estar no escopo.

### Segurança do CI/CD

- **Webhook:** só passa com a assinatura HMAC da própria app (no GitLab, o token), comparada em tempo constante. App inexistente e assinatura errada recebem a mesma resposta. As rotas públicas aceitam até 60 chamadas por minuto por IP e 120 por app.
- **Segredos em repouso:** a credencial do repositório, o segredo do webhook e as variáveis das apps ficam cifrados com `DOCKERPILOT_SECRETS_KEY` (AES-GCM). Sem a chave, ficam num arquivo 0600 dentro da pasta de dados. Se a chave mudar, a app avisa e o deploy para, em vez de subir sem as variáveis.
- **Credenciais do Git:** o token nunca vai para a linha de comando, só para o ambiente do git como `http.extraHeader`, restrito à origem do repositório. A deploy key SSH fica num arquivo temporário apagado no fim.
- **Status no commit:** o token só vai para o host do repositório (ou para a API oficial do github.com e do bitbucket.org) e o Dockpilot não segue redirecionamentos. Em repositório público o status fica visível para todos, por isso ele mostra só a etapa que falhou, nunca a mensagem de erro.
- **Variáveis e log:** as variáveis chegam ao container por arquivo (`--env-file`), nunca pela linha de comando. Valores que parecem segredo são mascarados no log, inclusive no que o deploy hook devolve ao CI:
  - nomes com `PASSWORD`, `TOKEN`, `KEY`, `SECRET` e afins;
  - URLs com senha;
  - padrões comuns de credencial.
- **Containers:** sobem com `no-new-privileges`, na rede `dockpilot`, com log rotativo e os limites de CPU e memória definidos.
- **Pré-deploy e tarefas:**
  - Os containers descartáveis seguem as mesmas regras e nunca recebem domínio.
  - São removidos mesmo quando o comando falha ou é cancelado, e as variáveis chegam a eles pelo mesmo `--env-file`.
  - A saída vai só para o log do painel, já mascarada: o Docker não guarda cópia em disco (`--log-driver none`).
  - Viewers e auditores leem o log das tarefas com os segredos mascarados.
  - Rodar, criar ou mudar uma tarefa exige operator e fica na auditoria.
- **Compose do repositório:** sem `DOCKERPILOT_CICD_ALLOW_PRIVILEGED=1`, o compose não pode usar:
  - `privileged`, `cap_add` além do padrão, `devices`;
  - `network_mode`, `pid` ou `ipc` do host;
  - `security_opt` que desliga o isolamento;
  - `volumes_from`, volumes externos, o socket do Docker, ou bind mount fora do repositório e de `DOCKERPILOT_CICD_BIND_ROOTS`;
  - `include`, `build.ssh` e `build.secrets`.

  Rótulos `traefik.*` e `dockpilot.*` são recusados sempre: domínios só pelo Dockpilot.
- **Nomes e domínios:** são únicos entre todas as organizações, e o domínio do próprio painel é recusado.
- **Senha de acesso:** o painel gera a senha com `crypto/rand` e a guarda cifrada como as variáveis.
  - Nos rótulos do container vai só o hash bcrypt.
  - O proxy remove o cabeçalho `Authorization` antes de a requisição chegar na app.
  - As apps nunca devolvem a senha: só *Mostrar a senha* e *Gerar outra senha*. Os dois exigem operator, respondem com `Cache-Control: no-store` e ficam na auditoria.
  - Chaves de API com escopo não leem nem trocam a senha, e não mudam a proteção.
- **Monitor:** acessa só o endereço público da release no ar, montado a partir da configuração da app, e não segue redirecionamentos. A senha de acesso só vai para o endereço da própria app.
- **Promoção:** só entre apps da mesma organização. A release de origem precisa estar visível para quem promove: uma chave com escopo não traz a release de uma app fora do escopo.
- **Papéis:** viewers e auditores veem apps, deploys, logs e a disponibilidade, com as variáveis mascaradas. Exigem operator:
  - deploy e rollback;
  - promover e aplicar a configuração;
  - mudar a configuração;
  - *Verificar agora*;
  - ver a senha de acesso.

| Variável | Padrão | Para que serve |
|---|---|---|
| `DOCKERPILOT_PUBLIC_URL` | vazio | Endereço público do painel: link nos alertas e domínio reservado |
| `DOCKERPILOT_CICD_WORKERS` | `2` | Builds ao mesmo tempo (1 a 16) |
| `DOCKERPILOT_CICD_TIMEOUT` | `30m` | Tempo máximo de uma execução, de 1 min a 6 h (`45m` ou só os minutos) |
| `DOCKERPILOT_CICD_JOB_WORKERS` | `4` | Tarefas agendadas rodando ao mesmo tempo, somando todas as apps (1 a 32) |
| `DOCKERPILOT_CICD_MONITOR_SECONDS` | `60` | Intervalo do monitor de disponibilidade, de 15 a 3600 s; `off` desliga |
| `DOCKERPILOT_CICD_SRC_DIR` | `<data>/cicd/src` | Checkouts dos apps compose. Com o painel em container, monte a pasta no mesmo caminho no host e no container (o `docker-compose.yml` já faz isso com `/var/lib/dockpilot/src`), senão os bind mounts do repositório não existem para o Docker e o deploy para com aviso |
| `DOCKERPILOT_CICD_BIND_ROOTS` | vazio | Pastas do host que um compose de repositório pode montar, separadas por vírgula |
| `DOCKERPILOT_CICD_ALLOW_PRIVILEGED` | vazio | `1` desliga a checagem do compose (só para repositórios de confiança) |
| `DOCKERPILOT_PROXY_IMAGE` | `traefik:v3.6` | Imagem do proxy de borda |
| `DOCKERPILOT_SOCKET_PROXY_IMAGE` | `tecnativa/docker-socket-proxy:v0.4.2` | Socket proxy somente leitura que o Traefik usa |
| `DOCKERPILOT_PROXY_DOCKER_SOCK` | `/var/run/docker.sock` | Socket do Docker no host do proxy (Podman, por exemplo) |
| `DOCKERPILOT_ACME_STAGING` | vazio | `1` usa o Let's Encrypt de testes |
| `DOCKERPILOT_PROBE_IMAGE` | `busybox:1.36` | Imagem que testa pela rede o app sem `HEALTHCHECK` |

Limites:

- O alvo das apps é um host Docker ou Podman, não um cluster Kubernetes.
- Cada app vive num host só.
- O proxy precisa das portas 80 e 443 livres nesse host.

## Por que não o Portainer MCP

O [Portainer MCP](https://github.com/portainer/portainer-mcp) expõe a API do Portainer. Ele é forte se a organização já vive dentro do Portainer (Edge, Helm, GitOps, centenas de rotas geradas do OpenAPI). Ele também pede uma instância Portainer, uma API key por pessoa e, por padrão, devolve um guia na primeira chamada antes de executar a ferramenta.

O Dockpilot cobre as mesmas áreas que importam para operar containers — vários ambientes, usuários e times, RBAC, stack com atualização e rollback, modo somente leitura, proxy Docker e Kubernetes quando faz sentido — e acrescenta o que o Portainer MCP não faz: diagnóstico, “algo quebrou”, auditoria de segurança, CVE com Trivy, drift de compose, Log Center, alertas, safe prune, backup de volume e trilha de auditoria. As descrições das ferramentas são escritas para o modelo, sem bloquear a primeira chamada.

Não reimplementamos Edge, Helm nem o catálogo inteiro de ~380 rotas do Portainer. Quem precisa administrar o produto Portainer continua no Portainer MCP. Quem precisa operar o Docker da organização usa o Dockpilot.

## Comparação

| Capacidade | Portainer MCP | Dockpilot |
|---|---|---|
| Onde roda | Na frente de um Portainer | No host, socket ou `ssh://`, sem Portainer |
| Vários ambientes | Endpoints do Portainer | `DOCKERPILOT_HOSTS` (local, SSH ou Podman). O tipo é detectado; `kind` manual continua valendo |
| Usuários, times, RBAC | Perfil ADMIN, via API do Portainer | Diretório local: admin, operator, auditor, viewer |
| Organizações | O próprio Portainer | Multi-tenant em `orgs.json` |
| Stack criar / atualizar | Sim, pela API do Portainer | Sim, com revisão do compose |
| Rollback de stack | Depende do fluxo GitOps | Revisão local + ship registrado |
| Somente leitura | `PORTAINER_READ_ONLY` | `DOCKERPILOT_READONLY` (API e MCP) |
| Proxy Docker | Sim, pelo endpoint Portainer | Sim, direto na Engine API, com guarda de path |
| Proxy Kubernetes | Sim | Sim, se `DOCKERPILOT_K8S_API` existir; senão explica que não está configurado |
| SSO | API key do Portainer | OIDC (issuer, client id, HMAC ou gateway) |
| Docker standalone | Pela API do Portainer | Socket ou `ssh://`, containers, compose, logs, terminal |
| Docker Swarm | Pela API do Portainer | Nativo: nós, serviços, tasks, logs, secrets, configs, escala, rolling update, rollback e stacks |
| Kubernetes | Proxy da API | Nativo: kubeconfig ou service account, vários clusters, workloads, pods, services, ingress, configmaps, secrets (só nomes), escala, rollout, undo, eventos, YAML, Helm e “o que quebrou” |
| “O que quebrou” | Não | `/broke` + `what_broke`: último ship, restarts, Log Center |
| Auditoria de segurança | Não é o foco | Privileged, `:latest`, portas, root |
| CVE | Não | Trivy |
| Drift de compose | Não | Compose local contra o que está rodando |
| Log Center | Não | Busca, incidentes, retenção |
| Alertas | Não | Telegram / Discord |
| Safe prune | Não | Relatório sem apagar sozinho |
| Backup | Backup do servidor Portainer | Backup de volume |
| Trilha de auditoria | Não | JSONL de toda escrita da API |
| Custo | Não | Estimativa USD/dia por reserva de CPU e memória |
| Descrições para IA | Geradas do OpenAPI; a primeira chamada pode devolver só o guia | Escritas para o modelo; `dockpilot_guidance` é opcional e não bloqueia |

## Frente a Arcane, Dockhand e Portainer

| | Arcane | Dockhand | Portainer | Dockpilot |
|---|---|---|---|---|
| Foco | Painel Docker moderno | Painel Docker leve | Plataforma com Edge e Swarm/K8s pela UI | Operação e MCP no host |
| Swarm | Parcial, quando exposto pela API | Não é o centro | Completo na UI | Completo na API, na UI e no MCP |
| Kubernetes | Não é o produto | Não é o produto | UI e proxy | Cliente nativo, vários clusters, diagnóstico |
| MCP | Não | Não | Portainer MCP, na frente do Portainer | MCP direto na Engine, no Swarm e no Kubernetes |
| GitOps, cofre, chaves por pessoa | Não nesse formato | Não | Mais no Business | Sim, no mesmo binário |

## O que o painel faz

| Área | O que você vê |
|---|---|
| Apps | Cada app com status, domínio, release atual, deploy, rollback, promoção entre ambientes, disponibilidade, proteção de acesso, logs, variáveis, webhook e previews |
| Deploys | Todas as execuções do CI/CD, com filtro e log ao vivo |
| Painel | Saúde do host, problemas, segurança |
| Algo quebrou | Relato do último ship e a sugestão: rollback, restart ou nada a fazer |
| Erros | Crash loop, OOM, exit code; dá para marcar como resolvido |
| Containers | Lista, ações, logs, terminal, investigação |
| Stacks | Projetos compose e revisão / rollback |
| Segurança | Score e findings |
| Log Center | Busca, incidentes, retenção em `/api/logs/incidents/retention` |
| Organização | Pessoas, times, SSO, custo, auditoria |
| Compose | `docker compose` de pastas do host e drift |
| Pipelines | CI/CD com YAML no repositório, por push, tag, pull request ou cron: testes em contêiner, build da imagem, deploy em compose ou Swarm com health check e rollback, preview por pull request, ambientes com *voltar versão*, diagnóstico de falha e métricas DORA |
| Repositórios | Git conectado (GitHub, GitLab, Gitea ou qualquer remoto): branches, commits, arquivos, comparação e webhook |
| Swarm | Nodes, serviços, stacks, segredos e configs; os nodes entram sozinhos quando o painel roda no manager |
| Kubernetes | Clusters por kubeconfig: workloads, pods, eventos e diagnóstico |
| MCP | As mesmas capacidades para Cursor, Claude e outros clientes stdio |

## Arquitetura

```
Browser  →  nginx + dockerpilot (API Go)
                ├─ socket Docker ou ssh://
                ├─ /data  (last-ship.json, resolved_problems.json, audit.jsonl, orgs.json, logs)
                │    └─ cicd/  (apps.json, runs/, src/, monitor/, inbox/ do MCP)
                └─ dockerpilot-mcp  (stdio, mesmo código de domínio)

Internet → Traefik (80/443, Let's Encrypt) → rede dockpilot → apps do CI/CD
              └─ socket proxy somente leitura → Docker
```

Estado operacional continua no Docker. O disco do Dockpilot guarda histórico, ships, revisões, diretório e auditoria. Não há Postgres.

## Subir

```bash
docker build -t redecoop/dockpilot:1.1.0 .
```

Variáveis mínimas (o compose deste repositório ainda aceita os nomes `DOCKPANEL_*`):

```env
DOCKERPILOT_ADMIN_EMAIL=voce@org.dev
DOCKERPILOT_ADMIN_PASSWORD=<sua-senha>
DOCKERPILOT_JWT_SECRET=<segredo-com-32-ou-mais>
DOCKERPILOT_HOSTS=[{"id":"local","label":"Docker","dockerHost":""}]
```

Opcionais: `DOCKERPILOT_SECRETS_KEY` (cofre e credenciais de git), `DOCKERPILOT_PUBLIC_URL`, `DOCKERPILOT_DELIVERY` (`apps`, `pipelines` ou `both`; fixa a entrega), `DOCKERPILOT_CI_WORKERS`, `DOCKERPILOT_READONLY=1`, `DOCKERPILOT_OIDC_ISSUER`, `DOCKERPILOT_OIDC_CLIENT_ID`, `DOCKERPILOT_OIDC_HMAC_SECRET`, `DOCKERPILOT_OIDC_ADMIN_GROUP`, `DOCKERPILOT_K8S_API`, `DOCKERPILOT_K8S_TOKEN`, `DOCKERPILOT_CPU_USD_HOUR`, `DOCKERPILOT_MEM_GB_USD_HOUR`, `DOCKERPILOT_DATA_DIR`, `DOCKERPILOT_COMPOSE_PATH`, `DOCKERPILOT_LOG_RETENTION_DAYS`, `DOCKERPILOT_TRIVY_CA`.

O scan de CVE usa o binário `trivy` se ele estiver no PATH; sem ele, roda o container `aquasec/trivy` e guarda a base no volume `dockerpilot-trivy-cache`. Em rede que inspeciona TLS (proxy corporativo), aponte `DOCKERPILOT_TRIVY_CA` para um arquivo PEM no host do Docker com o CA da empresa: ele entra no container somado aos CAs públicos, então os registries comuns continuam funcionando.

Papéis: `admin` administra pessoas, times e agentes; `operator` opera containers e stacks; `auditor` só lê, inclusive a trilha; `viewer` lê e não vê a trilha nem segredos (env, comando e opções de volume aparecem mascarados). Ninguém cria usuário, chave ou acesso de convidado com papel acima do próprio.

## Segurança

O painel controla o Docker do host: quem opera nele tem, na prática, root na máquina. Por isso:

- Sem `DOCKERPILOT_ADMIN_EMAIL` e `DOCKERPILOT_ADMIN_PASSWORD` a API responde 503. Rodar sem login exige `DOCKERPILOT_INSECURE_NO_AUTH=1`, de propósito.
- `DOCKERPILOT_JWT_SECRET` precisa de 32 caracteres ou mais. O segredo e a senha de exemplo deste repositório (`.env.example`, README) são recusados na subida. Sessões duram 24 h, e o logout revoga o token (lista em `revoked_tokens.json`).
- O cookie de sessão é `HttpOnly`, `SameSite=Strict` e `Secure` atrás de TLS. Escritas com cookie conferem `Origin`; WebSockets também.
- Login: 20 tentativas por minuto por IP e 10 falhas por conta em 15 minutos. Código TOTP vale uma vez só.
- Pastas de projeto (deploy, stacks, templates, drift) ficam dentro de `DOCKERPILOT_PROJECT_ROOTS`, `DOCKERPILOT_COMPOSE_PATH` ou `<data>/stacks`. Links simbólicos são recusados.
- Chaves de API e convidados com escopo de stack só alcançam containers dessa stack; ferramenta nova sem escopo declarado é negada.
- Backup de volume só grava dentro de `DOCKERPILOT_BACKUP_DIR`.
- Na imagem, o backend escuta só em `127.0.0.1:8080` e o nginx é a única porta publicada, com CSP e cabeçalhos de segurança.

| Variável | Padrão | Para que serve |
|---|---|---|
| `DOCKERPILOT_INSECURE_NO_AUTH` | vazio | `1` abre a API sem login (laboratório) |
| `DOCKERPILOT_ALLOWED_ORIGINS` | vazio | Origens extras aceitas em escritas e WebSocket, separadas por vírgula. Também liga o CORS |
| `DOCKERPILOT_TRUSTED_PROXIES` | vazio | IPs/CIDRs de proxies cujo `X-Forwarded-For` vale. Loopback (o nginx da imagem) já é confiável |
| `DOCKERPILOT_COOKIE_SECURE` | auto | `1` força o cookie `Secure` quando o TLS termina fora e o proxy não manda `X-Forwarded-Proto` |
| `DOCKERPILOT_PROJECT_ROOTS` | vazio | Pastas onde projetos compose podem estar, separadas por vírgula |
| `DOCKERPILOT_LISTEN` | `:$PORT` | Endereço do backend; a imagem usa `127.0.0.1:8080` |
| `DOCKERPILOT_METRICS_PUBLIC` | vazio | `1` deixa `/metrics` sem login (para o Prometheus) |
| `DOCKERPILOT_OIDC_ADMIN_GROUP`, `_OPERATOR_GROUP`, `_AUDITOR_GROUP` | vazio | Só grupos listados aqui dão papel; o resto entra como viewer |
| `DOCKERPILOT_OIDC_TRUST_ROLE_CLAIM` | vazio | `1` aceita a claim `role` do token |
| `DOCKERPILOT_OIDC_ALLOW_USERNAME` | vazio | `1` aceita `preferred_username`/`upn` quando não há `email` |
| `DOCKERPILOT_OIDC_ORG` | `default` | Organização dos usuários SSO |
| `DOCKERPILOT_GITOPS_ALLOW_HTTP` | vazio | `1` aceita repositório `http://` (sem TLS) |
| `DOCKERPILOT_REGISTRY_HOSTS` | `docker.io` | Registries que recebem `DOCKERPILOT_REGISTRY_USER/PASSWORD/TOKEN` |
| `DOCKERPILOT_TRIVY_DOCKER` | vazio | `1` roda o Trivy em container (com o socket) quando não há binário |
| `DOCKERPILOT_TRIVY_IMAGE` | `aquasec/trivy:0.58.1` | Imagem desse fallback |
| `DOCKERPILOT_K8S_ALLOW_PRIVILEGED` | vazio | `1` aceita pods privilegiados, `hostPath` e namespaces do host no apply |
| `DOCKERPILOT_LDAP_INSECURE` | vazio | `1` permite LDAP sem TLS |

Ao atualizar de uma versão anterior: todos precisam entrar de novo (o formato do token mudou), um `DOCKERPILOT_JWT_SECRET` curto impede a subida, e quem usava SSO precisa definir os grupos `DOCKERPILOT_OIDC_*_GROUP` (não há mais nomes padrão). No desenvolvimento, o proxy do Vite já preserva o `Host`; se a UI rodar em outra origem, coloque-a em `DOCKERPILOT_ALLOWED_ORIGINS`.

## Subir num Docker Swarm (todos os nodes sozinhos)

Num manager do cluster, na pasta do repositório:

```bash
./deploy/swarm/install.sh
```

O script cria a chave do agente (secret `dockpilot_agent_key`), gera `deploy/swarm/dockpilot.env` com o segredo das sessões, a chave do cofre e a senha do admin (mostrada uma vez) e sobe a stack `dockpilot` de [`deploy/swarm/dockpilot-stack.yml`](deploy/swarm/dockpilot-stack.yml):

- `dockpilot_app`: o painel, num manager, lendo o cluster pelo socket dele;
- `dockpilot_agent`: o agente em **todos** os nodes (`mode: global`), servindo o Docker de cada node só na rede overlay cifrada da stack, sem porta publicada e com a chave em cada pedido.

O painel lê a lista de tarefas do agente no manager e registra cada node como um ambiente (`node-<hostname>`), sem configurar nada à mão. Um node que entra no cluster ganha o agente e aparece em até 20 s no seletor, com containers, logs, métricas, terminal, alertas e deploy; um node que sai, cai ou perde o agente some do seletor. A tela **Swarm** mostra o cluster inteiro: papel, líder, estado, disponibilidade, CPU, memória, versão do Docker, tarefas e o agente de cada node, com um botão para abrir o node. A mesma leitura está em `GET /api/swarm/discovery` (`POST /api/swarm/discovery/scan` lê agora) e na ferramenta MCP `swarm_cluster`.

A imagem padrão é `ghcr.io/eduardo20694/dockpanel:latest`, que o CI publica para amd64 e arm64 a cada push na branch principal e em tags `v*`. Se o pacote for privado, faça `docker login ghcr.io` no manager antes (o script usa `--with-registry-auth`). Outras opções: `DOCKPILOT_IMAGE`, `DOCKPILOT_PORT` (padrão 8083) e `DOCKPILOT_STACK`. Para atualizar, rode o script de novo. Entre os nodes, a rede cifrada precisa do protocolo ESP (IP 50) liberado, além das portas do Swarm (2377/tcp, 7946/tcp+udp, 4789/udp). Com vários managers, fixe o painel num deles (comentário em `placement`) para o volume de dados não mudar de node.

Sem o agente, o manager ainda mostra todos os nodes e as tarefas; só não abre o Docker de dentro de cada um. `DOCKERPILOT_SWARM_DISCOVERY=0` desliga a descoberta; `DOCKERPILOT_SWARM_AGENT` e `DOCKERPILOT_SWARM_AGENT_NETWORK` dão o nome do serviço e da rede do agente quando a stack tem outro nome.

### Editar stacks do Swarm (inclusive as do Portainer)

Na tela **Swarm**, cada stack tem **Editar**, e **Nova stack** cria uma. O editor abre o compose da stack que está rodando:

- se ela foi subida pelo Dockpilot, abre o último compose subido daqui; se alguém mudou os serviços por fora depois (Portainer, CLI), o editor avisa e oferece o compose do que está rodando;
- se ela veio do Portainer ou do `docker stack deploy`, o Dockpilot escreve o compose a partir dos serviços: imagem, comando, env, portas, redes, volumes, secrets e configs (como `external`), healthcheck, labels e todo o `deploy` (réplicas ou `global`, `placement`, recursos, `restart_policy`, `update_config`). Subir esse compose sem mudar nada mantém os serviços como estão.

O node continua no compose, como no Portainer (`deploy.placement.constraints`). Antes de subir, o Dockpilot confere cada constraint (`node.hostname`, `node.role`, `node.id`, `node.labels.*`, `engine.labels.*`, `node.platform.*`) contra os nodes do cluster. O Docker aceitaria um hostname digitado errado, ou um node que está down ou em drain, e deixaria as tarefas pendentes sem erro; aqui o deploy para e diz qual serviço e por quê (os nodes que existem, ou o node que atende mas está fora), com **Subir mesmo assim** se for de propósito (um node que ainda vai entrar). Ao lado do editor ficam os valores aceitos neste cluster: o hostname e os labels de cada node.

Cada deploy feito pelo painel ou pelo MCP vira uma versão, com quem subiu e quando; **Voltar para esta** sobe de novo uma versão, com a mesma checagem (volumes não são apagados). Abrir o compose exige o papel de operador, porque ele traz valores de ambiente; quem é viewer vê as versões sem o compose. Na API: `GET /api/swarm/stacks/{nome}/compose`, `POST /api/swarm/stacks` (`{name, compose, force}`; 422 com `problems` quando nenhum node atende), `GET /api/swarm/stacks/{nome}/revisions` e `POST /api/swarm/stacks/{nome}/rollback`.

No MCP: `swarm_stack_compose` abre, `swarm_stack_deploy` sobe (com `force`), `swarm_stack_revisions` e `swarm_stack_rollback` voltam versões; todas respeitam o `host_id` (inclusive `ssh://`) e uma chave limitada a uma stack só mexe nela.

O deploy usa o `docker` CLI, como o Portainer (a imagem do Dockpilot já traz). Sem o CLI, o Dockpilot só cria imagem, portas e réplicas, e por isso recusa um compose que peça mais (placement, env, redes, volumes…) em vez de subir algo diferente do escrito.

## Acessibilidade

O painel é feito para ser usado só com teclado e com leitor de tela, nos temas Dia e Noite:

- o primeiro `Tab` mostra **Pular para o conteúdo**; ao trocar de tela, o foco vai para o título da página, que também dá nome à aba e é anunciado;
- `⌘K` / `Ctrl+K` abre a paleta (combobox: setas escolhem, `Enter` abre, `Esc` fecha e devolve o foco);
- modais e o menu do celular prendem o foco enquanto abertos, fecham com `Esc` e devolvem o foco para quem os abriu; fechado, o menu do celular fica fora do `Tab`;
- status das execuções, gráficos e carregamentos têm texto para leitor de tela; erros e confirmações de ações são anunciados;
- contraste AA nos dois temas e animações reduzidas com `prefers-reduced-motion`.

Os testes e2e rodam o [axe](https://github.com/dequelabs/axe-core) em todas as telas, nos dois temas, e falham com qualquer violação séria ou crítica das WCAG 2.2 AA, além de testar o teclado na paleta, nos modais e no menu do celular.

## Desenvolvimento

Go 1.25+ e Node 20+.

```bash
cp .env.example .env   # troque DOCKERPILOT_ADMIN_PASSWORD e DOCKERPILOT_JWT_SECRET
cd backend && go test ./... && go run ./cmd/server
cd frontend && npm ci && npm test && npm run dev
```

| Serviço | URL |
|---|---|
| UI | http://localhost:5173 |
| API | http://localhost:8080 |

Testes de ponta a ponta da interface:

```bash
cd frontend && npx playwright install chromium && npm run test:e2e
```

O MCP:

```bash
cd backend && go build -o dockerpilot-mcp ./cmd/mcp
```

Ferramentas novas em relação ao painel antigo: `list_environments`, `list_users`, `create_user`, `list_teams`, `create_team`, `add_team_member`, `create_stack`, `update_stack`, `rollback_stack`, `docker_proxy`, `kubernetes_proxy`, `what_broke`, `resolve_problem`, `list_audit`, `cost_insights`, `dockpilot_guidance` e as do CI/CD (`list_apps`, `app_status`, `list_runs`, `run_logs`, `deploy_app`, `rollback_app`, `promote_app`, `apply_config`, `cancel_run`). As ferramentas de diagnóstico, Trivy, drift, prune, backup e logs continuam.

## Descoberta do ambiente

Com `kind` vazio ou `auto` em `DOCKERPILOT_HOSTS`, o Dockpilot lê o daemon. Sem Swarm, a experiência é Docker ou Podman (pelo socket `podman.sock` ou pelo nome que o daemon anuncia). Com Swarm ativo, um manager abre a gestão; um worker mostra o motivo e esconde essa gestão. Um kubeconfig vira um ambiente por contexto. A conta de serviço em `/var/run/secrets/kubernetes.io/serviceaccount` entra sozinha. `kind`, `context` e `DOCKERPILOT_KUBECONFIG` continuam valendo quando a detecção não basta ou quando há mais de um contexto. O seletor mostra tipo, papel, status e o motivo. `list_environments` devolve o mesmo. Num manager de Swarm com o agente instalado (veja *Subir num Docker Swarm*), cada node do cluster entra no seletor sozinho.

## Pipelines: CI/CD com YAML no repositório

As **Apps** (acima) são o caminho curto: um repositório vira um container no ar com domínio e HTTPS. As **Pipelines** (**Entrega → Pipelines**) são para quem quer controlar cada passo: um `.dockpilot.yml` com testes, build, push e deploy em compose, stack ou serviço do Swarm, com gatilhos por tag, PR e cron, aprovação, ambientes e métricas DORA. As duas convivem; os dados das pipelines ficam em `DATA_DIR/pipelines`. Os webhooks dividem a mesma URL: IDs `repo_…` vão para as pipelines e IDs `app_…` para as apps.

### Apps, Pipelines ou as duas

Cada painel escolhe o que oferece em **Organização → Entrega**: só as Apps, só as Pipelines ou as duas. Só admins trocam. A escolha vale para todo mundo e para tudo de uma vez:

- o menu, a paleta de comandos e o painel inicial mostram só o que está ligado; quem abre um link antigo de uma tela desligada vê o motivo e um atalho para a outra;
- a API do lado desligado responde `409` com `"code": "delivery_off"`, webhooks incluídos, e nada dele roda: nem fila, nem agendamento, nem monitor;
- o `dockerpilot-mcp` lê o mesmo arquivo a cada chamada: a lista de ferramentas só traz o lado ligado (`list_apps`, `deploy_app`… ou `cicd_*` e `git_*`) e um agente que guardou a lista antiga recebe o motivo em vez de rodar algo. Ninguém precisa reiniciar o painel nem o MCP.

Nada é apagado ao desligar: ao ligar de novo, apps, pipelines, históricos e segredos voltam como estavam. A troca entra na auditoria. Sem escolha salva, o Dockpilot decide pelo que já existe: as duas quando há apps e pipelines, só o lado que tem dados quando só um tem, e Apps numa instalação nova. Para fixar a escolha pelo ambiente (o painel mostra e não deixa trocar), use `DOCKERPILOT_DELIVERY=apps`, `pipelines` ou `both`. A escolha fica em `DATA_DIR/delivery.json`.

O Dockpilot leva o código do repositório até o Docker ou o Swarm, sem outro servidor de CI.

**Repositórios** (`/git`). HTTPS com token ou SSH com deploy key. A credencial e o segredo do webhook ficam cifrados com `DOCKERPILOT_SECRETS_KEY` e nunca voltam pela API. O segredo aparece uma vez, ao conectar ou ao gerar outro. Pela tela dá para testar a conexão e navegar por branches, tags, commits, arquivos e comparar duas refs.

**Pipelines** (`/cicd`). Cada pipeline aponta para um repositório e um host Docker e escolhe o que dispara uma execução:

| Gatilho | Como |
|---|---|
| Push | Webhook assinado em `/api/cicd/webhook/<repo>` (GitHub, GitLab, Gitea) ou polling (`pollSeconds`, mínimo 30) |
| Tag | Glob em `tags`, por exemplo `v*` |
| Pull request | `pullRequests: true`: testa o PR que aponta para as branches do pipeline. Código de PR não vê o cofre, não faz push nem deploy, e a imagem ganha a tag `pr-<n>-<commit>` |
| Manual | Botão Executar, API ou a ferramenta MCP `cicd_run` |
| Agendamento | Cron por pipeline (`0 3 * * *`, `@daily`, `*/15 9-18 * * 1-5`) com fuso, branch e variáveis próprias |

Os passos vêm do `.dockpilot.yml` do repositório, lido no commit da execução. Sem o arquivo, valem os passos salvos no painel.

**Pipeline automática.** Ao criar uma pipeline, o botão *Gerar a partir do repositório* (ou `GET /api/cicd/repos/<id>/suggest`, ou a ferramenta MCP `cicd_suggest_pipeline`) lê o commit e escreve os passos: testes para Node (npm, pnpm, yarn, Bun), Deno, Go, Python (pip, Poetry, uv, Pipenv), Rust, Java (Maven, Gradle), PHP, Ruby, .NET e Elixir, inclusive em monorepo (`backend/`, `frontend/`); imagem quando há `Dockerfile`; e deploy quando há `docker-compose.yml` (compose) ou `docker-stack.yml` (Swarm, com push para o registry). A resposta lista o que foi detectado e o que conferir antes da primeira execução.

```yaml
env:
  NODE_ENV: test
steps:
  - name: testes
    image: node:20-alpine
    run: npm ci && npm test
    artifacts: [dist]            # volta para o workspace dos passos seguintes
  - name: imagem
    build:
      image: ghcr.io/acme/api
      tags: ["{{short}}", latest]
      push: true
  - name: produção
    only: [main]                 # globs de branch ou tag
    deploy:
      type: compose              # compose | stack | service
      file: docker-compose.yml
      project: api
      healthTimeout: 2m          # segundos (120) ou duração (2m)
```

Os passos `run` rodam em contêineres com o workspace em `/workspace`. Variáveis disponíveis: `CI`, `DOCKPILOT_COMMIT`, `DOCKPILOT_SHORT`, `DOCKPILOT_REF`, `DOCKPILOT_REF_TYPE`, `DOCKPILOT_TAG`, `DOCKPILOT_RUN`, `DOCKPILOT_RUN_ID`, `DOCKPILOT_PIPELINE`, `DOCKPILOT_REPO`, `DOCKPILOT_PR`, `DOCKPILOT_PREVIEW` (`1` nas execuções de preview) e `DOCKPILOT_IMAGE` (a última imagem construída). Nas strings valem `{{sha}}`, `{{short}}`, `{{ref}}`, `{{branch}}`, `{{tag}}`, `{{run}}`, `{{pipeline}}` e `{{image}}`.

**Variáveis por execução.** Uma execução manual ou agendada pode levar variáveis (`TARGET=staging`, `SUITE=full`): no corpo de `POST /api/cicd/pipelines/<id>/run` (`{"vars": {...}}`), no campo *Variáveis* do botão Executar ou no parâmetro `vars` de `cicd_run`. Elas entram no ambiente de todos os passos, por cima do `env:` do arquivo, e nas strings como `{{var.NOME}}`. Nomes começam com letra ou `_`; `CI` e `DOCKPILOT_*` são reservados. Ficam gravadas na execução, aparecem nela e voltam iguais num *Executar de novo*.

Segredos do cofre no grupo do pipeline (`secretsFrom`, padrão `ci-<nome>`) viram variáveis de ambiente e são mascarados no log. `REGISTRY_USERNAME`, `REGISTRY_PASSWORD` e `REGISTRY_SERVER` fazem o login no registry para o push e para o deploy no Swarm.

**Tempo real.** A tela da execução e o painel do CI/CD recebem eventos do servidor (SSE) em `GET /api/cicd/runs/<id>/events` (estado, log a partir de `?offset=` e `done`) e `GET /api/cicd/events` (resumo a cada mudança). O log aparece linha a linha, sem polling. As respostas levam `X-Accel-Buffering: no`, que o nginx da imagem respeita; atrás de outro proxy, desligue o buffering para esses caminhos. Se o stream não estiver disponível, a tela volta a consultar a cada 2 s sozinha.

**Previews por pull request.** Com *Ambientes de preview por PR* ligado na pipeline (`previews: true`), cada pull request do próprio repositório para uma das branches da pipeline roda os testes, constrói a imagem (`pr-<n>-<commit>`, sem push) e sobe num ambiente só dele, ao lado de produção: projeto compose ou stack `<nome>-pr-<n>`. Os passos de deploy que rodam são os que a branch de destino rodaria (o `only:` é comparado com ela); `type: service` é pulado, porque atualizaria o serviço de produção. Antes de subir, o Dockpilot reescreve uma cópia do compose:

- portas fixas do host (`80:8080`) viram portas aleatórias, e o link de cada serviço aparece na execução e na tela do CI/CD (`<endereço dos previews>:<porta>`; sem endereço, o host do deploy);
- `container_name` e o `name:` do topo saem; rotas do Traefik ficam desligadas (`traefik.enable=false`), porque o domínio é o de produção;
- pastas do host e volumes `external` viram volumes do próprio preview, sem os dados de produção;
- no Swarm, cada serviço roda uma réplica (`global` vira `replicated`);
- compose com `privileged`, socket do Docker ou `network_mode`/`pid`/`ipc: host` é recusado.

Um novo push no PR atualiza o mesmo ambiente. Quando o PR é fechado ou mergeado (webhook do GitHub, GitLab ou Gitea), as execuções dele são canceladas e o ambiente sai: containers, rede, volumes, a stack e as imagens do PR. Previews sem atividade saem depois de `previewTtlHours` (padrão 168 h), e cada pipeline tem no máximo 10 no ar. Previews não esperam aprovação, não fazem rollback e não recebem os segredos do cofre. PRs de fork nunca ganham preview: com *Pull requests* ligado eles só rodam os testes. Preview de stack num Swarm com vários nodes precisa de imagens que todos os nodes consigam baixar, já que a do PR fica só no host do build. Liste e remova em `GET /api/cicd/previews` e `DELETE /api/cicd/previews/<id>`, na tela do CI/CD ou pelas ferramentas MCP `cicd_previews` e `cicd_preview_remove`.

O deploy confere a saúde depois de subir. No compose, os contêineres precisam ficar de pé (e saudáveis, se houver healthcheck) sem reiniciar. No Swarm, o rolling update precisa convergir. Se não ficar saudável, o Dockpilot volta para a versão anterior e marca a execução como revertida. Com `requireApproval`, os testes e o build rodam e o deploy espera uma aprovação de até 24 horas. Quem disparou não aprova o próprio deploy, a não ser um admin. O resultado vai para o commit (GitHub, GitLab, Gitea), para os canais de notificação e para a auditoria.

### Para quem opera: agendamentos, ambientes, diagnóstico e métricas

**Agendamentos.** Na aba *Agendamentos* da pipeline (ou `POST /api/cicd/pipelines/<id>/schedules`, ou `cicd_schedule_save`), cada pipeline tem até 20 crons: cinco campos ou `@hourly`, `@daily`, `@weekly`, `@monthly`, com nomes de mês e dia (`mon-fri`) e fuso (`America/Sao_Paulo`; padrão UTC). O intervalo mínimo é 5 minutos. A tela mostra o cron em português ("dias úteis às 09:00"), as próximas execuções e o resultado da última. Um horário não dispara se a execução anterior do mesmo agendamento ainda está rodando, e um horário perdido por mais de 30 minutos (painel desligado) não é recuperado depois. Pausar, editar e apagar: `PUT` e `DELETE` em `/api/cicd/pipelines/<id>/schedules/<sid>`.

**Ambientes e rollback.** `GET /api/cicd/environments` (e a seção *Ambientes* do CI/CD) mostra, para cada destino de deploy (host + compose/stack/serviço), a versão no ar, a anterior, a última tentativa, os deploys de 30 dias e o histórico. *Voltar versão* (`POST /api/cicd/pipelines/<id>/rollback`, ou `cicd_rollback`) redeploya a versão anterior saudável sem rodar testes nem build e sem esperar aprovação; com `runId` (ou `to_run_id`) volta para uma execução específica. Se o último deploy falhou e o rollback automático já agiu, volta para a versão que está no ar. Fica na auditoria.

**Diagnóstico de falha.** Uma execução que falhou ou foi revertida ganha um diagnóstico na própria tela (`GET /api/cicd/runs/<id>/diagnosis`, ou `cicd_diagnose`): o passo que quebrou, a causa provável (disco, memória, tempo, registry, imagem, rede, porta, build, dependência, compilação, testes, saúde, permissão ou configuração), dicas do que fazer, as linhas de erro do log, os commits que entraram desde o último sucesso na mesma branch e se o mesmo commit já passou antes (teste instável). `GET /api/cicd/runs/<id>/lines?step=testes&grep=FAIL&context=3&tail=200` (ou `cicd_logs`) devolve só o log de um passo, filtrado.

**Métricas DORA.** `/cicd/metrics` (ou `GET /api/cicd/metrics?days=30&pipeline=<id>`, ou `cicd_metrics`) mede as quatro métricas de entrega, com o nível (elite, alto, médio, baixo) e a comparação com o período anterior: frequência de deploy, lead time (do commit ao deploy saudável), taxa de falha de mudanças e tempo de recuperação (até o rollback automático ou o próximo deploy bom). Mostra também deploys por dia, duração e fila (p50/p95), os passos mais lentos e os que mais falham, e os commits que falharam e passaram com o mesmo código (flaky). Previews de PR ficam fora das métricas.

**Para um agente.** `cicd_run` devolve na hora; `cicd_wait` espera a execução terminar (até 30 min) ou parar na aprovação e, se falhar, já traz o diagnóstico. Um ciclo completo fica `cicd_run` → `cicd_wait` → `cicd_diagnose`/`cicd_logs` → corrigir → `cicd_retry` ou `cicd_rollback`.

Variáveis:

| Variável | Para quê |
|---|---|
| `DOCKERPILOT_CI_WORKERS` | Execuções em paralelo (padrão 2). Um pipeline nunca roda duas ao mesmo tempo |
| `DOCKERPILOT_PUBLIC_URL` | Endereço do painel, usado no link do status do commit |
| `DOCKERPILOT_CI_EXECUTOR=1` | Faz o `dockerpilot-mcp` também executar a fila quando roda sem o painel |
| `DOCKERPILOT_CI_ALLOW_FILE=1` | Aceita repositórios `file://` (testes e espelhos locais) |

Ferramentas MCP: `cicd_overview`, `cicd_pipelines`, `cicd_runs`, `cicd_run_status`, `cicd_run`, `cicd_wait`, `cicd_cancel`, `cicd_approve`, `cicd_retry`, `cicd_redeploy`, `cicd_rollback`, `cicd_environments`, `cicd_diagnose`, `cicd_logs`, `cicd_metrics`, `cicd_schedules`, `cicd_schedule_save`, `cicd_schedule_delete`, `cicd_validate`, `cicd_suggest_pipeline`, `cicd_pipeline_save`, `cicd_pipeline_delete`, `cicd_previews`, `cicd_preview_remove`, `git_repos`, `git_repo_add`, `git_refs`, `git_commits`, `git_tree`, `git_file` e `git_compare`. Chaves de convidado e chaves com escopo de stack ou host não usam CI/CD. Chaves e usuários com papel `viewer` veem métricas, ambientes, diagnósticos e logs, mas não disparam, não voltam versão, não agendam e não apagam pipelines.

## GitOps, cofre e atendimento

Uma stack pode apontar para um repositório (URL, branch, caminho do compose e deploy key). O sync entra por webhook HMAC (GitHub ou GitLab) ou por polling, mostra o diff e aplica em modo automático ou com aprovação. Healthcheck ruim dispara rollback. O histórico cai na auditoria.

Segredos ficam cifrados com AES-GCM. A chave mestra é `DOCKERPILOT_SECRETS_KEY`, que também cifra as credenciais de repositório, os segredos de webhook e as variáveis das apps do CI/CD. O valor não volta na API. No deploy ele vira env ou arquivo; uma app do CI/CD recebe os segredos da stack com o nome dela. Compose com senha em texto ganha um aviso para migrar ao cofre.

Imagens são conferidas no Docker Hub, GHCR ou registry privado. A atualização pode esperar aprovação ou seguir política automática, com rollback e notificação.

Consultor entra com chave de poucas horas, escopo de stack e host, revogação imediata e linha do tempo. O terminal web (xterm.js) respeita papel e somente leitura e grava os comandos. O relatório de atendimento sai em Markdown e PDF. Templates (Postgres, Redis, Nginx+SSL, n8n, MySQL, MongoDB, Traefik, Grafana+Prometheus) sobem em um clique e mandam a senha para o cofre.

As mesmas operações existem como tools MCP.

## Licença de uso

Self-hosted. Segredos ficam no ambiente, nunca no compose commitado.
