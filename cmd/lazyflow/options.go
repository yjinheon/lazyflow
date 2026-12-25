package main

import (
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
)

type options struct {
	server   string
	readOnly bool
}

// parseOptions reads the command line. It is strict, because an option that goes
// unnoticed means acting on another server, or changing one meant to be left alone.
func parseOptions(args []string) (options, error) {
	var o options
	flags := flag.NewFlagSet("lazyflow", flag.ContinueOnError)
	flags.StringVar(&o.server, "server", "", "name of a server from the servers section of the config file")
	flags.BoolVar(&o.readOnly, "read-only", false, "never change anything in Airflow")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if flags.NArg() > 0 { // the package ignores every option after it
		return o, fmt.Errorf("unexpected argument %q: a server is chosen with -server NAME", flags.Arg(0))
	}
	var err error
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "server" && o.server == "" {
			err = errors.New("-server needs a name")
		}
	})
	return o, err
}

func newClient(cfg app.AirflowConfig) *api.Client {
	return api.NewClient(api.ClientConfig{
		BaseURL:  cfg.BaseURL,
		Username: cfg.Auth.Username,
		Password: cfg.Auth.Password,
		Token:    cfg.Auth.Token,
		AuthType: cfg.Auth.Type,
		ReadOnly: cfg.ReadOnly,
		Timeout:  app.ParseDuration(cfg.Timeout, 30*time.Second),
	})
}
