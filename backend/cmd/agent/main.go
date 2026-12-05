// Agente remoto: conecta de dentro para fora no Dockpilot.
package main

import (
	"crypto/tls"
	"crypto/x509"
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
	server := flag.String("server", os.Getenv("DOCKERPILOT_AGENT_SERVER"), "URL do Dockpilot")
	token := flag.String("token", os.Getenv("DOCKERPILOT_AGENT_TOKEN"), "token de uso único")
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
	if *server == "" || *token == "" {
		log.Fatal("informe --listen (agente do Swarm) ou --server e --token (túnel)")
	}
	log.Printf("agente apontando para %s", *server)
	httpClient := &http.Client{Timeout: 20 * time.Second}
	resp, err := httpClient.Post(*server+"/api/agents/exchange", "application/json", strings.NewReader(`{"token":"`+*token+`"}`))
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		log.Fatalf("exchange %d %s", resp.StatusCode, body)
	}
	log.Printf("certificado emitido (%d bytes). Mantendo o túnel.", len(body))
	u, err := url.Parse(*server)
	if err != nil {
		log.Fatal(err)
	}
	u.Scheme = "wss"
	if u.Scheme == "https" {
		u.Scheme = "wss"
	}
	if strings.HasPrefix(*server, "http://") {
		u.Scheme = "ws"
	}
	u.Path = "/api/agents/tunnel"
	d := websocket.Dialer{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}}
	for {
		c, _, err := d.Dial(u.String(), nil)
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
