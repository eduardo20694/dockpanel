// Agente remoto: conecta de dentro para fora no Dockpilot.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"dockerpilot/internal/agent"

	"github.com/gorilla/websocket"
)

func main() {
	server := flag.String("server", os.Getenv("DOCKERPILOT_AGENT_SERVER"), "URL do Dockpilot (https://)")
	flagToken := flag.String("token", "", "token de uso único (prefira DOCKERPILOT_AGENT_TOKEN: argumentos aparecem em ps)")
	listen := flag.String("listen", os.Getenv("DOCKERPILOT_AGENT_LISTEN"), "modo Swarm: endereço onde servir o Docker deste node, ex. :9001")
	socket := flag.String("socket", envOr("DOCKERPILOT_AGENT_SOCKET", "/var/run/docker.sock"), "socket do Docker deste node")
	health := flag.Bool("health", false, "checa o agente local (healthcheck) e sai")
	flag.Parse()
	if *health {
		os.Exit(checkHealth(*listen))
	}
	if *listen != "" {
		serveSwarm(*listen, *socket)
		return
	}
	token := os.Getenv("DOCKERPILOT_AGENT_TOKEN")
	if *flagToken != "" {
		log.Printf("aviso: --token fica visível na lista de processos; use DOCKERPILOT_AGENT_TOKEN")
		token = *flagToken
	}
	if *server == "" || token == "" {
		log.Fatal("informe --listen (agente do Swarm) ou --server e DOCKERPILOT_AGENT_TOKEN (túnel)")
	}
	u, err := url.Parse(*server)
	if err != nil || u.Host == "" {
		log.Fatal("URL do servidor inválida")
	}
	insecure := os.Getenv("DOCKERPILOT_AGENT_INSECURE") == "1"
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && insecure:
		log.Printf("aviso: http sem TLS — o token trafega em claro")
	default:
		log.Fatal("use https:// (ou DOCKERPILOT_AGENT_INSECURE=1 para http em laboratório)")
	}
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile := os.Getenv("DOCKERPILOT_AGENT_CA"); caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			log.Fatal(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			log.Fatal("DOCKERPILOT_AGENT_CA sem certificado válido")
		}
		tlsConf.RootCAs = pool
	}
	log.Printf("agente apontando para %s", u.Redacted())
	httpClient := &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsConf, Proxy: http.ProxyFromEnvironment},
		// Never follow a redirect with the token in the body.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	payload, _ := json.Marshal(map[string]string{"token": token})
	resp, err := httpClient.Post(strings.TrimSuffix(u.String(), "/")+"/api/agents/exchange", "application/json", bytes.NewReader(payload))
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		log.Fatalf("exchange %d %s", resp.StatusCode, body)
	}
	log.Printf("certificado emitido (%d bytes). Mantendo o túnel.", len(body))
	tunnel := *u
	tunnel.Scheme = "wss"
	if u.Scheme == "http" {
		tunnel.Scheme = "ws"
	}
	tunnel.Path = "/api/agents/tunnel"
	d := websocket.Dialer{TLSClientConfig: tlsConf, HandshakeTimeout: 20 * time.Second}
	for {
		c, _, err := d.Dial(tunnel.String(), nil)
		if err != nil {
			log.Printf("túnel: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
		time.Sleep(15 * time.Second)
		_ = c.Close()
	}
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// serveSwarm is the agent of a Swarm node: a global service on the overlay
// network of the Dockpilot stack, serving this node's Docker to the server.
func serveSwarm(listen, socket string) {
	key, err := agent.ReadKey()
	if err != nil {
		log.Fatalf("chave do agente: %v", err)
	}
	if key != "" && !agent.ValidKey(key) {
		log.Fatal("chave do agente inválida: use de 16 a 128 caracteres entre letras, números, - e _ (ex. openssl rand -hex 32)")
	}
	if key == "" {
		log.Printf("aviso: sem chave (secret dockpilot_agent_key); qualquer serviço na rede do agente usa o Docker deste node")
	}
	if _, err := os.Stat(socket); err != nil {
		log.Fatalf("socket do Docker: %v (monte /var/run/docker.sock no serviço)", err)
	}
	host, _ := os.Hostname()
	log.Printf("agente do Swarm em %s servindo o Docker de %s", listen, host)
	srv := &http.Server{Addr: listen, Handler: agent.NewDockerProxy(socket, key), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func checkHealth(listen string) int {
	if listen == "" {
		listen = ":9001"
	}
	if strings.HasPrefix(listen, ":") {
		listen = "127.0.0.1" + listen
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + listen + agent.HealthPath)
	if err != nil {
		log.Print(err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
