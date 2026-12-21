package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoServeCmd() *cobra.Command {
	var addr, dbPath, corsAllowlist string
	var allowTailscale bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve a Tailscale-only, read-only VCTO status HTTP API (runner)",
		Long:  "Tailscale-only, read-only HTTP server for runner. No writes, no POST. Use with Tailscale ACL as perimeter.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dbPath == "" {
				dbPath = vcto.DefaultLedgerPath
			}
			var allowlist []string
			if strings.TrimSpace(corsAllowlist) != "" {
				for _, v := range strings.Split(corsAllowlist, ",") {
					v = strings.TrimSpace(v)
					if v != "" {
						allowlist = append(allowlist, v)
					}
				}
			}
			cfg := vcto.ServeConfig{
				DBPath:         dbPath,
				Addr:           addr,
				AllowTailscale: allowTailscale,
				CORSAllowlist:  allowlist,
			}
			mux := vcto.NewServeMux(cfg)
			srv := &http.Server{
				Addr:              addr,
				Handler:           mux,
				ReadHeaderTimeout: 5 * time.Second,
			}
			ctx, stop := context.WithCancel(cmd.Context())
			defer stop()
			go func() {
				<-ctx.Done()
				shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(shutCtx)
			}()
			fmt.Fprintf(cmd.ErrOrStderr(), "vcto serve listening on %s (tailscale=%v) ledger=%s\n", addr, allowTailscale, dbPath)
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8089", "listen address")
	cmd.Flags().StringVar(&dbPath, "db", vcto.DefaultLedgerPath, "path to the local VCTO SQLite ledger")
	cmd.Flags().BoolVar(&allowTailscale, "allow-tailscale", false, "allow non-loopback Tailscale clients (ACL is the perimeter)")
	cmd.Flags().StringVar(&corsAllowlist, "cors-allowlist", "", "comma-separated allowed CORS Origins (deny-by-default)")
	return cmd
}
