package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/panyam/chakra/surfaces/profiles"
)

// useProfile sets the flags that the --profile spec gives and the user didn't,
// and makes this process the profile's server. With no profile it does
// nothing and returns nil. The --demo model has a config of its own, so then
// only the sessions come from the profile.
func useProfile(fl *flag.FlagSet, spec string, demo bool, workspace []string) (*profiles.Claim, error) {
	p, err := profiles.Open(spec)
	if p == nil || err != nil {
		return nil, err
	}
	values, err := p.Flags()
	if err != nil {
		return nil, err
	}
	if demo {
		delete(values, "config")
		delete(values, "workspace-config")
	}
	fl.Visit(func(f *flag.Flag) { delete(values, f.Name) })
	for name, value := range values {
		if err := fl.Set(name, value); err != nil {
			return nil, err
		}
	}
	claim, err := p.Serve(workspace)
	if err != nil {
		return nil, err
	}
	if claim.Note != "" {
		fmt.Fprintln(os.Stderr, "note:", claim.Note)
	}
	return claim, nil
}
