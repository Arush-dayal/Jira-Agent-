// Command agentd is the backend: it listens on a Unix socket for the TUI and
// runs one agent goroutine per ticket.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agentd/internal/agent"
	"agentd/internal/config"
	"agentd/internal/llm"
	"agentd/internal/orchestrator"
	"agentd/internal/server"
)

func main() {
	home, _ := os.UserHomeDir()
	socket := flag.String("socket", filepath.Join(home, ".agentd", "agentd.sock"), "Unix socket path")
	data := flag.String("data", filepath.Join(home, ".agentd"), "data directory (runs; each holds its clone while active)")
	max := flag.Int("max", 7, "maximum agents running at once")
	cfgPath := flag.String("config", "config.yaml", "config file: models, base_branch, allowed_repos")
	check := flag.Bool("check", false, "send two test requests to the enabled model (plain chat, then a tool call), print the result and exit")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	model, modelID, err := cfg.Model()
	if err != nil {
		log.Fatal(err)
	}

	keyEnv := model.APIKeyEnv
	if keyEnv == "" {
		keyEnv = "AGENTD_MODEL_KEY"
	}
	client := llm.New(os.Getenv(keyEnv))
	client.Headers, client.ReasoningEffort = model.Headers, model.ReasoningEffort
	if client.Key == "" {
		log.Printf("warning: %s is not set; requests go out without a bearer token", keyEnv)
	}
	if *check {
		os.Exit(checkModel(client, model, modelID))
	}
	if err := os.MkdirAll(*data, 0o700); err != nil {
		log.Fatal(err)
	}
	ln, err := listen(*socket)
	if err != nil {
		log.Fatal(err)
	}

	o := orchestrator.New(*max, filepath.Join(*data, "runs"), agent.Deps{
		LLM:      client,
		Model:    model,
		NotesDir: filepath.Join(*data, "repo-notes"),
	}, cfg.RepoAllowed, cfg.BaseBranch)
	srv := &http.Server{Handler: server.Handler(o), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		log.Print("shutting down: stopping agents")
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("agentd listening on %s (max %d agents, branches from %s, model %s at %s)", *socket, *max, cfg.BaseBranch, modelID, model.Endpoint)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	o.Shutdown(30 * time.Second)
	os.Remove(*socket)
}

// listen creates the socket, removing a stale one only if nothing answers on it.
func listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return nil, errors.New("another agentd is already listening on " + path)
	}
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	os.Chmod(path, 0o600) // best effort: Windows ignores Unix modes
	return ln, nil
}
