#!/usr/bin/env bash
# Build + up na VPS a partir deste repositório.
# Para usar uma imagem publicada: DOCKERPILOT_IMAGE=redecoop/dockpilot:<versão> ./scripts/deploy-vps.sh --pull
set -euo pipefail

cd "$(dirname "$0")/.."

if [[ ! -f .env ]]; then
  echo "Crie .env a partir de .env.vps.example (ou cole vars no Portainer)."
  exit 1
fi

if [[ "${1:-}" == "--pull" ]]; then
  echo "==> Pull ${DOCKERPILOT_IMAGE:-dockpilot:latest}"
  docker compose pull
  docker compose up -d
else
  echo "==> Build + up"
  docker compose up -d --build
fi

echo ""
docker compose ps
IP="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
echo "Painel: http://${IP:-localhost}:8083"
echo "Logs:  docker compose logs -f dockpanel"
