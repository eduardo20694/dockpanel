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

	"github.com/gorilla/websocket"
)

func main() {
	server := flag.String("server", os.Getenv("DOCKERPILOT_AGENT_SERVER"), "URL do Dockpilot (https://)")
	flagToken := flag.String("token", "", "token de uso único (prefira DOCKERPILOT_AGENT_TOKEN: argumentos aparecem em ps)")
	flag.Parse()
	token := os.Getenv("DOCKERPILOT_AGENT_TOKEN")
	if *flagToken != "" {
		log.Printf("aviso: --token fica visível na lista de processos; use DOCKERPILOT_AGENT_TOKEN")
		token = *flagToken
	}
	if *server == "" || token == "" {
		log.Fatal("informe --server e DOCKERPILOT_AGENT_TOKEN")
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
