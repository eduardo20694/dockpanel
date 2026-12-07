# Dockpilot

Painel e servidor MCP para operar Docker em organizações. Roda no host, fala com o socket ou com `ssh://`, e não precisa de um Portainer no meio.

O módulo Go é `dockerpilot`. O binário do painel é `dockerpilot` e o do MCP é `dockerpilot-mcp`. Variáveis `DOCKERPILOT_*` são as oficiais. `DOCKPANEL_*` continua valendo quando a nova não está definida, e o header `X-Dockpanel-Host` ainda é aceito ao lado de `X-Dockerpilot-Host`.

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

## Frente a Arcane, Dockhand e Portainer

| | Arcane | Dockhand | Portainer | Dockpilot |
|---|---|---|---|---|
| Foco | Painel Docker moderno | Painel Docker leve | Plataforma com Edge e Swarm/K8s pela UI | Operação e MCP no host |
| Swarm | Parcial, quando exposto pela API | Não é o centro | Completo na UI | Completo na API, na UI e no MCP |
| Kubernetes | Não é o produto | Não é o produto | UI e proxy | Cliente nativo, vários clusters, diagnóstico |
| MCP | Não | Não | Portainer MCP, na frente do Portainer | MCP direto na Engine, no Swarm e no Kubernetes |
| GitOps, cofre, chaves por pessoa | Não nesse formato | Não | Mais no Business | Sim, no mesmo binário |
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

## O que o painel faz

| Área | O que você vê |
|---|---|
| Painel | Saúde do host, problemas, segurança |
| Algo quebrou | Relato do último ship e a sugestão: rollback, restart ou nada a fazer |
| Erros | Crash loop, OOM, exit code; dá para marcar como resolvido |
| Containers | Lista, ações, logs, terminal, investigação |
| Stacks | Projetos compose e revisão / rollback |
| Segurança | Score e findings |
| Log Center | Busca, incidentes, retenção em `/api/logs/incidents/retention` |
| Organização | Pessoas, times, SSO, custo, auditoria |
| Deploy | `docker compose` e drift |
| CI/CD | Pipelines por push, tag, pull request ou cron: testes em contêiner, build da imagem, deploy em compose ou Swarm com health check e rollback, preview por pull request, ambientes com *voltar versão*, diagnóstico de falha e métricas DORA |
| Repositórios | Git conectado (GitHub, GitLab, Gitea ou qualquer remoto): branches, commits, arquivos, comparação e webhook |
| MCP | As mesmas capacidades para Cursor, Claude e outros clientes stdio |

## Arquitetura

```
Browser  →  nginx + dockerpilot (API Go)
                ├─ socket Docker ou ssh://
                ├─ /data  (last-ship.json, resolved_problems.json, audit.jsonl, orgs.json, logs)
                └─ dockerpilot-mcp  (stdio, mesmo código de domínio)
```

Estado operacional continua no Docker. O disco do Dockpilot guarda histórico, ships, revisões, diretório e auditoria. Não há Postgres.

## Subir

```bash
docker build -t redecoop/dockpilot:1.1.0 .
```

Variáveis mínimas (o compose deste repositório ainda aceita os nomes `DOCKPANEL_*`):

```env
DOCKERPILOT_ADMIN_EMAIL=voce@org.dev
DOCKERPILOT_ADMIN_PASSWORD=senha-forte
DOCKERPILOT_JWT_SECRET=<segredo-com-32-ou-mais>
DOCKERPILOT_HOSTS=[{"id":"local","label":"Docker","dockerHost":""}]
```

Opcionais: `DOCKERPILOT_SECRETS_KEY` (cofre e credenciais de git), `DOCKERPILOT_PUBLIC_URL`, `DOCKERPILOT_CI_WORKERS`, `DOCKERPILOT_READONLY=1`, `DOCKERPILOT_OIDC_ISSUER`, `DOCKERPILOT_OIDC_CLIENT_ID`, `DOCKERPILOT_OIDC_HMAC_SECRET`, `DOCKERPILOT_OIDC_ADMIN_GROUP`, `DOCKERPILOT_K8S_API`, `DOCKERPILOT_K8S_TOKEN`, `DOCKERPILOT_CPU_USD_HOUR`, `DOCKERPILOT_MEM_GB_USD_HOUR`, `DOCKERPILOT_DATA_DIR`, `DOCKERPILOT_COMPOSE_PATH`, `DOCKERPILOT_LOG_RETENTION_DAYS`, `DOCKERPILOT_TRIVY_CA`.

O scan de CVE usa o binário `trivy` se ele estiver no PATH; sem ele, roda o container `aquasec/trivy` e guarda a base no volume `dockerpilot-trivy-cache`. Em rede que inspeciona TLS (proxy corporativo), aponte `DOCKERPILOT_TRIVY_CA` para um arquivo PEM no host do Docker com o CA da empresa: ele entra no container somado aos CAs públicos, então os registries comuns continuam funcionando.

Papéis: `admin` administra pessoas e times; `operator` opera containers e stacks; `auditor` só lê, inclusive a trilha; `viewer` lê e não vê a trilha.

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

## Desenvolvimento

Go 1.25+ e Node 20+.

```bash
cp .env.example .env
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

Ferramentas novas em relação ao painel antigo: `list_environments`, `list_users`, `create_user`, `list_teams`, `create_team`, `add_team_member`, `create_stack`, `update_stack`, `rollback_stack`, `docker_proxy`, `kubernetes_proxy`, `what_broke`, `resolve_problem`, `list_audit`, `cost_insights`, `dockpilot_guidance`. As ferramentas de diagnóstico, Trivy, drift, prune, backup e logs continuam.

## Descoberta do ambiente

Com `kind` vazio ou `auto` em `DOCKERPILOT_HOSTS`, o Dockpilot lê o daemon. Sem Swarm, a experiência é Docker ou Podman (pelo socket `podman.sock` ou pelo nome que o daemon anuncia). Com Swarm ativo, um manager abre a gestão; um worker mostra o motivo e esconde essa gestão. Um kubeconfig vira um ambiente por contexto. A conta de serviço em `/var/run/secrets/kubernetes.io/serviceaccount` entra sozinha. `kind`, `context` e `DOCKERPILOT_KUBECONFIG` continuam valendo quando a detecção não basta ou quando há mais de um contexto. O seletor mostra tipo, papel, status e o motivo. `list_environments` devolve o mesmo. Num manager de Swarm com o agente instalado (veja *Subir num Docker Swarm*), cada node do cluster entra no seletor sozinho.

## CI/CD com git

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

Segredos ficam cifrados com AES-GCM. A chave mestra é `DOCKERPILOT_SECRETS_KEY`. O valor não volta na API. No deploy ele vira env ou arquivo. Compose com senha em texto ganha um aviso para migrar ao cofre.

Imagens são conferidas no Docker Hub, GHCR ou registry privado. A atualização pode esperar aprovação ou seguir política automática, com rollback e notificação.

Consultor entra com chave de poucas horas, escopo de stack e host, revogação imediata e linha do tempo. O terminal web (xterm.js) respeita papel e somente leitura e grava os comandos. O relatório de atendimento sai em Markdown e PDF. Templates (Postgres, Redis, Nginx+SSL, n8n, MySQL, MongoDB, Traefik, Grafana+Prometheus) sobem em um clique e mandam a senha para o cofre.

As mesmas operações existem como tools MCP.

## Licença de uso

Self-hosted. Segredos ficam no ambiente, nunca no compose commitado.
