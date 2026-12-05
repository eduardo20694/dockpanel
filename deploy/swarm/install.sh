#!/bin/sh
# Instala (ou atualiza) o Dockpilot num Docker Swarm. Rode num manager:
#
#   ./deploy/swarm/install.sh
#
# Na primeira vez cria a chave do agente (secret dockpilot_agent_key) e um
# arquivo dockpilot.env com o segredo das sessões, a chave do cofre e a
# senha do admin, que ficam para as próximas atualizações. Variáveis:
#   DOCKPILOT_STACK   nome da stack (padrão dockpilot)
#   DOCKPILOT_IMAGE   imagem (padrão a publicada pelo CI)
#   DOCKPILOT_PORT    porta do painel (padrão 8083)
#   DOCKPILOT_ENV     arquivo de configuração (padrão dockpilot.env aqui)
set -eu

here=$(cd "$(dirname "$0")" && pwd)
stack=${DOCKPILOT_STACK:-dockpilot}
envfile=${DOCKPILOT_ENV:-$here/dockpilot.env}

if [ "$(docker info --format '{{.Swarm.ControlAvailable}}' 2>/dev/null)" != "true" ]; then
  echo "Rode num manager do Swarm (docker swarm init cria um)." >&2
  exit 1
fi

rand() { head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

if ! docker secret inspect dockpilot_agent_key >/dev/null 2>&1; then
  rand | docker secret create dockpilot_agent_key - >/dev/null
  echo "chave do agente criada (secret dockpilot_agent_key)"
fi

if [ ! -f "$envfile" ]; then
  umask 077
  pass=$(rand | cut -c1-20)
  cat > "$envfile" <<CONF
# Gerado por install.sh em $(date -u +%Y-%m-%dT%H:%M:%SZ). Guarde: sem ele as sessões
# caem e o cofre não abre. Edite e rode o install.sh de novo para aplicar.
DOCKPANEL_JWT_SECRET=$(rand)
DOCKPANEL_SECRETS_KEY=$(rand)
DOCKPANEL_ADMIN_EMAIL=admin@dockpilot.local
DOCKPANEL_ADMIN_PASSWORD=$pass
CONF
  echo "configuração criada em $envfile"
  echo "login: admin@dockpilot.local / $pass"
fi

set -a
. "$envfile"
set +a
DOCKPILOT_STACK=$stack
export DOCKPILOT_STACK

docker stack deploy --with-registry-auth --prune -c "$here/dockpilot-stack.yml" "$stack"

nodes=$(docker node ls -q | wc -l | tr -d ' ')
ip=$(docker info --format '{{.Swarm.NodeAddr}}' 2>/dev/null || true)
echo
echo "Dockpilot no ar em http://${ip:-<ip-do-manager>}:${DOCKPILOT_PORT:-8083}"
echo "Agente em todos os $nodes node(s): cada um aparece no seletor de ambientes em até 20 s."
echo "Acompanhe: docker stack ps $stack"
