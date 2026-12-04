package cli

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const defaultCallbackPort = 53682

func resolveServer(flag string) (string, error) {
	if s := strings.TrimRight(strings.TrimSpace(flag), "/"); s != "" {
		return s, nil
	}
	gc, err := config.LoadGlobal()
	if err != nil {
		return "", err
	}
	return hosted.ConfiguredServer(gc), nil
}

func dial(server string) (*hosted.Client, error) {
	return hosted.Dial(server, hosted.DefaultStore(), hosted.Options{})
}

var (
	browserLogin = hosted.Login
	deviceLogin  = hosted.DeviceLogin
)

func loginCmd() *cobra.Command {
	var server string
	var noBrowser bool
	var remote bool
	var timeout time.Duration
	var port int
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to satelle-server (browser OAuth, or --remote device flow)",
		Long: `login runs the browser OAuth flow against the server, stores the tokens in the
per-user credential store ($XDG_CONFIG_HOME/satelle) and records the server
in ~/.satelle/config.toml so one sign-in serves every repo. SATELLE_TOKEN, when
set, is used instead of the stored login by every other command.

The default browser flow waits for the callback on 127.0.0.1 of this machine
(--callback-port, --no-browser). --remote uses the OAuth device flow (RFC 8628)
instead: it prints a verification URL and a code, so the login is approved in a
browser on any other machine, with no listener and no port forward.
--callback-port and --no-browser are refused with --remote.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if remote && (cmd.Flags().Changed("callback-port") || cmd.Flags().Changed("no-browser")) {
				return errors.New("--callback-port and --no-browser apply only to the browser flow and cannot be used with --remote")
			}
			srv, err := resolveServer(server)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var cred hosted.Credential
			if remote {
				opts := hosted.DeviceLoginOptions{Out: out}
				if cmd.Flags().Changed("timeout") {
					opts.Timeout = timeout
				}
				cred, err = deviceLogin(cmd.Context(), nil, srv, opts)
			} else {
				if hosted.NoDisplay(os.Getenv, runtime.GOOS) {
					fmt.Fprintln(cmd.ErrOrStderr(), "No display detected (SSH session or no DISPLAY/WAYLAND_DISPLAY): run satelle login --remote to approve from a browser on any other machine.")
				}
				opts := hosted.LoginOptions{Timeout: timeout, Out: out, Port: port}
				if !noBrowser {
					opts.OpenBrowser = hosted.OpenBrowser
				}
				cred, err = browserLogin(cmd.Context(), nil, srv, opts)
			}
			if err != nil {
				return err
			}
			return finishLogin(cmd, srv, cred)
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server URL (recorded machine-wide)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the authorize URL instead of opening a browser")
	cmd.Flags().BoolVar(&remote, "remote", false, "sign in with the device flow: print a URL and code to approve in a browser on any machine; opens no listener or browser")
	cmd.Flags().DurationVar(&timeout, "timeout", 3*time.Minute, "how long to wait for approval (with --remote, defaults to the issuer's code lifetime)")
	cmd.Flags().IntVar(&port, "callback-port", defaultCallbackPort, "loopback port for the browser callback (0 picks a free port)")
	return cmd
}

func finishLogin(cmd *cobra.Command, srv string, cred hosted.Credential) error {
	out := cmd.OutOrStdout()
	store := hosted.FileStore{}
	if err := store.Save(cred); err != nil {
		return err
	}
	if err := config.SaveGlobalHostedServer(srv); err != nil {
		return err
	}
	c, err := hosted.Dial(srv, store, hosted.Options{})
	if err != nil {
		return err
	}
	defer c.Close()
	who, err := c.Account.GetMe(cmd.Context(), &satellepb.GetMeRequest{})
	if err != nil {
		var unknown *hosted.UnknownSubjectError
		if errors.As(err, &unknown) {
			return unknown
		}
		fmt.Fprintf(out, "Signed in to %s (could not fetch identity: %v)\n", srv, hosted.Describe("AccountService.GetMe", err))
		return nil
	}
	_ = c.RecordIdentity(who)
	printPrincipal(cmd, srv, who)
	return nil
}

func logoutCmd() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Forget the stored credential for the server on this machine",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			srv, err := resolveServer(server)
			if err != nil {
				return err
			}
			if err := (hosted.FileStore{}).Delete(srv); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged out of %s.\n", srv)
			if hosted.SessionToken() != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is still set; the session token remains active.\n", hosted.SessionTokenEnv)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server URL")
	return cmd
}

func whoamiCmd() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Print who the credential signs in as",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			srv, err := resolveServer(server)
			if err != nil {
				return err
			}
			c, err := dial(srv)
			if err != nil {
				return err
			}
			defer c.Close()
			who, err := c.Account.GetMe(cmd.Context(), &satellepb.GetMeRequest{})
			if err != nil {
				return hosted.Describe("whoami", err)
			}
			if err := c.RecordIdentity(who); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "identity not stored: %v\n", err)
			}
			printPrincipal(cmd, srv, who)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server URL")
	return cmd
}

func printPrincipal(cmd *cobra.Command, server string, p *satellepb.GetMeResponse) {
	name := p.GetDisplayName()
	if name == "" {
		name = p.GetEmail()
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s as %s <%s> (role %s)\n", server, name, p.GetEmail(), p.GetRole())
}
