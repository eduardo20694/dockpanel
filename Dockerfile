# Build + push (no PC):
#   docker build -t redecoop/dockwatch:1.0.0 .
#   docker push redecoop/dockwatch:1.0.0

FROM golang:1.25-alpine AS backend-build
WORKDIR /src
ENV GOPROXY=https://proxy.golang.org,https://goproxy.io,direct
ENV GOSUMDB=sum.golang.org
COPY backend/go.mod backend/go.sum ./
RUN for i in 1 2 3 4 5; do go mod download && break || sleep $((i * 3)); done
COPY backend/ .
RUN CGO_ENABLED=0 go build -o /dockerpilot ./cmd/server \
 && CGO_ENABLED=0 go build -o /dockerpilot-mcp ./cmd/mcp \
 && CGO_ENABLED=0 go build -o /dockerpilot-agent ./cmd/agent

FROM node:20-alpine AS frontend-build
WORKDIR /app
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ .
RUN npm run build

# Trivy vem de uma imagem com versão fixa, em vez de um script baixado de main.
FROM aquasec/trivy:0.58.1 AS trivy

FROM nginx:1.27-alpine
# Docker CLI + compose plugin (pacotes assinados do Alpine): tela Deploy via socket montado
# Trivy: scan de imagens
ENV TZ=America/Sao_Paulo
# O backend escuta só dentro do container; o nginx é a única porta publicada.
ENV DOCKERPILOT_LISTEN=127.0.0.1:8080
# git + openssh-client: checkout do CI/CD (token via http.extraHeader, deploy key via ssh)
# docker-cli-buildx: build com BuildKit (--progress=plain, cache, multi-stage)
RUN apk add --no-cache ca-certificates docker-cli docker-cli-buildx docker-cli-compose git openssh-client tzdata \
 && ln -snf /usr/share/zoneinfo/$TZ /etc/localtime \
 && echo $TZ > /etc/timezone
COPY --from=trivy /usr/local/bin/trivy /usr/local/bin/trivy
COPY --from=backend-build /dockerpilot /usr/local/bin/dockerpilot
COPY --from=backend-build /dockerpilot-mcp /usr/local/bin/dockerpilot-mcp
COPY --from=backend-build /dockerpilot-agent /usr/local/bin/dockerpilot-agent
RUN ln -sf /usr/local/bin/dockerpilot /usr/local/bin/dockpanel
COPY --from=frontend-build /app/dist /usr/share/nginx/html
COPY docker/nginx.conf /etc/nginx/conf.d/default.conf
COPY docker/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
EXPOSE 80
ENTRYPOINT ["/entrypoint.sh"]
