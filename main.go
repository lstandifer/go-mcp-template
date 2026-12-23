/*
Copyright © 2026 Leslie Standifer
*/

// Command go-mcp-template serves managed targets to AI assistants over the Model
// Context Protocol, speaking either stdio or Streamable HTTP at /mcp.
//
// It runs standalone with a JSON target file (--config / GO_MCP_TEMPLATE_CONFIG),
// or alongside the inventory API (--inventory-server / INVENTORY_API_SERVER)
// using either bearer tokens or mTLS client-certificate auto-enrollment.
//
// With --listen (or GO_MCP_TEMPLATE_LISTEN) it serves Streamable HTTP at /mcp.
// Setting GATEWAY_ENROLL_URL and GATEWAY_SERVER_NAME additionally enrolls with
// gateway-mcp and serves a mutual-TLS listener (default :8443) for the gateway
// and its template management API.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	iofs "io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/gatewaytls"
	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/server"
	"github.com/lstandifer/go-mcp-template/internal/targets"
	"github.com/lstandifer/go-mcp-template/internal/templatehost"
)

// version is stamped at build time from the release tag (-X main.version=...).
var version = "dev"

// templates are the built-in prompt templates in templates/, served as MCP
// prompts.
//
//go:embed templates/*.md
var templates embed.FS

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "go-mcp-template:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("go-mcp-template", flag.ContinueOnError)
	configPath := fs.String("config", "",
		"JSON file listing targets and credentials, for running without the inventory (env GO_MCP_TEMPLATE_CONFIG)")
	inventoryServer := fs.String("inventory-server", "",
		"The inventory api to read targets and credentials from, e.g. https://inventory.example (env INVENTORY_API_SERVER)")
	inventoryPort := fs.Int("inventory-port", 0,
		"Port of the inventory api server if not given in --inventory-server, e.g. 3000 (env INVENTORY_API_PORT)")
	inventoryToken := fs.String("inventory-token", "",
		"Bearer token / api key used to authenticate with the inventory server (env INVENTORY_BEARER_TOKEN, INVENTORY_API_KEY)")
	listen := fs.String("listen", "",
		"Serve Streamable HTTP at /mcp on this address, e.g. :8091, instead of stdio (env GO_MCP_TEMPLATE_LISTEN)")
	skipTLS := fs.Bool("inventory-skip-tls-verify", false,
		"Do not verify the inventory api's TLS certificate (env INVENTORY_SKIP_TLS_VERIFY)")
	inventoryCA := fs.String("inventory-ca-file", "",
		"CA certificate bundle for verifying the inventory api's TLS certificate (env INVENTORY_CA_FILE)")
	inventoryIdentityDir := fs.String("inventory-identity-dir", "",
		"Directory for this server's persistent mTLS client certificate and key (env INVENTORY_IDENTITY_DIR)")
	customTemplatesDir := fs.String("custom-templates", "",
		"Folder of your own prompt templates, served beside the built-in ones and replacing any of the same name; may be missing (env GO_MCP_TEMPLATE_CUSTOM_TEMPLATES)")
	showVersion := fs.Bool("version", false, "Print the version and exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	cfg := firstSet(*configPath, env("GO_MCP_TEMPLATE_CONFIG"))
	invServer := firstSet(*inventoryServer, env("INVENTORY_API_SERVER"))
	addr := firstSet(*listen, env("GO_MCP_TEMPLATE_LISTEN"))

	var (
		reg targets.Registry
		inv *inventory.Client
	)

	switch {
	case cfg != "" && invServer != "":
		return errors.New("set either a config file or an inventory server, not both")

	case cfg != "":
		file, err := targets.LoadFile(cfg)
		if err != nil {
			return err
		}
		reg = file

	case invServer != "":
		key := firstSet(*inventoryToken, env("INVENTORY_BEARER_TOKEN"), env("INVENTORY_API_KEY"), env("INVENTORY_TOKEN"))
		port := *inventoryPort
		if port == 0 {
			port = envInt("INVENTORY_API_PORT")
		}
		var mtlsOpt *bool
		if v := env("INVENTORY_MTLS"); v != "" {
			b := envBool("INVENTORY_MTLS")
			mtlsOpt = &b
		}
		invClient, err := inventory.NewWithOptions(inventory.Options{
			Server:        invServer,
			Port:          port,
			Key:           key,
			SkipTLSVerify: *skipTLS || envBool("INVENTORY_SKIP_TLS_VERIFY"),
			CAFile:        firstSet(*inventoryCA, env("INVENTORY_CA_FILE")),
			IdentityDir:   firstSet(*inventoryIdentityDir, env("INVENTORY_IDENTITY_DIR")),
			ServiceName:   "go-mcp-template",
			Version:       version,
			MTLS:          mtlsOpt,
		})
		if err != nil {
			return err
		}
		if addr == "" && key == "" && !invClient.UsingMTLS() {
			return errors.New("over stdio set INVENTORY_BEARER_TOKEN (or INVENTORY_API_KEY), or point INVENTORY_API_SERVER at an https:// URL for mTLS")
		}
		inv = invClient
		reg = targets.NewInventory(invClient)

	default:
		return errors.New("set --config to a targets file, or --inventory-server to read targets from the inventory")
	}

	exportDir := env("GO_MCP_TEMPLATE_EXPORT_DIR")
	if addr == "" && exportDir == "" {
		exportDir = filepath.Join(os.TempDir(), "go-mcp-template-exports")
	}
	exports := server.NewExports(env("GO_MCP_TEMPLATE_PUBLIC_URL"), exportDir)

	srv := server.New(reg, inv, version,
		server.WithExports(exports),
		server.WithState(env("GO_MCP_TEMPLATE_STATE_DIR")),
	)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if inv != nil {
		inv.StartEnrollment(ctx)
	}

	prompts, err := iofs.Sub(templates, "templates")
	if err != nil {
		return err
	}
	customTplDir := firstSet(*customTemplatesDir, env("GO_MCP_TEMPLATE_CUSTOM_TEMPLATES"))
	reload, err := server.WatchPrompts(ctx, srv, prompts, customTplDir)
	if err != nil {
		return fmt.Errorf("prompt templates: %w", err)
	}

	if addr != "" {
		var gw *gatewaytls.Manager
		gwOpts, err := gatewaytls.FromEnv("go-mcp-template", version, slog.New(slog.NewTextHandler(os.Stderr, nil)))
		if err != nil {
			return err
		}
		if gwOpts != nil {
			if gw, err = gatewaytls.New(*gwOpts); err != nil {
				return err
			}
			go gw.Run(ctx)
		}
		verify, err := server.VerifierWithGateway(inv, env("GO_MCP_TEMPLATE_TOKEN"), gw)
		if err != nil {
			return err
		}
		tpl := server.TemplateAPI{
			Store:   &templatehost.Store{BuiltinFS: prompts, CustomDir: customTplDir},
			Changed: reload,
		}
		return server.ServeHTTP(ctx, srv, addr, verify, exports, gw, tpl)
	}

	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("mcp server: %w", err)
	}
	return nil
}

func env(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func envBool(name string) bool {
	v, err := strconv.ParseBool(env(name))
	return err == nil && v
}

func envInt(name string) int {
	v, err := strconv.Atoi(env(name))
	if err != nil {
		return 0
	}
	return v
}

func firstSet(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
