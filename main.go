package main

import (
	"encoding/json"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	_ "time/tzdata"

	"github.com/alireza0/s-ui/app"
	"github.com/alireza0/s-ui/cmd"
	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/internal/ownership"
	"github.com/alireza0/s-ui/service"
)

func runApp(mode string) {
	dir := os.Getenv("SUI_HANDOFF_DIR")
	if dir != "" && (mode != "shadow" || os.Getenv("SUI_RUNTIME_LOCK") == "") {
		log.Fatal("export requires shadow mode and SUI_RUNTIME_LOCK")
	}
	if mode != "controller" {
		release, err := ownership.Acquire(os.Getenv("SUI_RUNTIME_LOCK"))
		if err != nil {
			log.Fatal("embedded runtime ownership: ", err)
		}
		defer release()
	}
	app := app.NewApp()

	err := app.InitMode(mode)
	if err != nil {
		log.Fatal(err)
	}

	if dir != "" {
		if err = service.CheckHandoff(database.GetDB(), dir); err != nil {
			log.Fatal("handoff preflight: ", err)
		}
	}
	err = app.Start()
	if err != nil {
		log.Fatal(err)
	}

	sigCh := make(chan os.Signal, 1)
	// Trap shutdown signals
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	for {
		sig := <-sigCh

		switch sig {
		case syscall.SIGHUP:
			if err := app.RestartApp(); err != nil {
				// Exit like a failed first start does, so the service manager
				// reports the failure and its log carries the reason, instead
				// of a process that runs without its web server.
				app.Stop()
				log.Fatal("restart failed: ", err)
			}
		default:
			running := app.GetCore() != nil && app.GetCore().IsRunning()
			if err := app.Shutdown(); err != nil {
				log.Fatal(err)
			}
			if dir != "" {
				if !running {
					log.Fatal("cannot hand off stopped core")
				}
				if err := service.BeginHandoff(database.GetDB(), dir, os.Getenv("SUI_RUNTIME_LOCK")); err != nil {
					log.Fatal(err)
				}
				log.Print("handoff prepared")
			}
			return
		}
	}
}

// Read an exported configuration without opening SQLite, listeners or a
// runtime lock. Never include input values or decoder errors in the output.
func checkAgentConfig(r io.Reader, w io.Writer) int {
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(raw) > limit {
		return 2
	}
	issues := fleet.CompareEmbedded(raw)
	if err := json.NewEncoder(w).Encode(issues); err != nil {
		return 2
	}
	if len(issues) > 0 {
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--grants" {
		if _, err := os.Stat(config.GetDBPath()); err != nil {
			log.Fatal(err)
		}
		if err := database.OpenDB(config.GetDBPath()); err != nil {
			log.Fatal(err)
		}
		if err := service.SwitchAccess(database.GetDB(), os.Args[2]); err != nil {
			log.Fatal(err)
		}
		st, err := service.AccessState(database.GetDB())
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("grants mode=%s sequence=%d verified", st.Mode, st.ID)
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--return-handoff" {
		lock := os.Getenv("SUI_RUNTIME_LOCK")
		if lock == "" {
			log.Fatal("ownership lock required")
		}
		release, err := ownership.Acquire(lock)
		if err != nil {
			log.Fatal(err)
		}
		defer release()
		if err := database.OpenDB(config.GetDBPath()); err != nil {
			log.Fatal(err)
		}
		if err := service.ReturnHandoff(database.GetDB(), os.Args[2], lock); err != nil {
			log.Fatal(err)
		}
		log.Print("final ledger committed, handoff closed")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-agent-config" {
		os.Exit(checkAgentConfig(os.Stdin, os.Stdout))
	}
	mode := os.Getenv("SUI_MODE")
	switch {
	case len(os.Args) == 1:
	case os.Args[1] == "--mode" || strings.HasPrefix(os.Args[1], "--mode="):
		flags := flag.NewFlagSet("sui", flag.ExitOnError)
		flags.StringVar(&mode, "mode", mode, "legacy, shadow or controller")
		flags.Parse(os.Args[1:])
		if flags.NArg() != 0 || mode == "" {
			log.Fatal("expected --mode legacy|shadow|controller")
		}
	default:
		cmd.ParseCmd()
		return
	}
	if mode == "" {
		mode = "legacy"
	}
	runApp(mode)
}
