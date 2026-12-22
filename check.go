package main

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloverstd/tcping/ping"
	"github.com/cloverstd/tcping/ping/http"
	"github.com/spf13/cobra"
)

type checkPolicy struct {
	statuses []string
	maxTime  time.Duration
	certDays int
}

func (o *options) checkPolicy(cmd *cobra.Command, target *url.URL) (checkPolicy, error) {
	var p checkPolicy
	for _, name := range []string{"expect-status", "max-time", "cert-expire-days"} {
		if cmd.Flags().Changed(name) && !o.check {
			return p, fmt.Errorf("--%s requires --check", name)
		}
	}
	if !o.check {
		return p, nil
	}
	if target.Scheme == "http" || target.Scheme == "https" {
		p.statuses = []string{"200"}
	}
	if cmd.Flags().Changed("expect-status") {
		if p.statuses == nil {
			return p, fmt.Errorf("--expect-status requires HTTP or HTTPS")
		}
		p.statuses = strings.Split(o.expectStatus, ",")
		for i, v := range p.statuses {
			v = strings.TrimSpace(v)
			code, err := strconv.Atoi(v)
			if err != nil || len(v) != 3 || code < 100 || code > 599 {
				return p, fmt.Errorf("invalid HTTP status %q", v)
			}
			p.statuses[i] = v
		}
	}
	if cmd.Flags().Changed("max-time") {
		d, err := positiveDuration("max-time", o.maxTime)
		if err != nil {
			return p, err
		}
		p.maxTime = d
	}
	if cmd.Flags().Changed("cert-expire-days") {
		if target.Scheme != "https" && target.Scheme != "wss" {
			return p, fmt.Errorf("--cert-expire-days requires HTTPS or WSS")
		}
		if o.certDays < 1 || o.certDays > 106751 {
			return p, fmt.Errorf("--cert-expire-days must be 1-106751")
		}
		p.certDays = o.certDays
	}
	return p, nil
}

func (p checkPolicy) evaluate(s *ping.Stats) error {
	if s.Error != nil {
		// HTTP errors may include the URL with its query string.
		if e, ok := s.Error.(*url.Error); ok {
			return e.Err
		}
		return s.Error
	}
	if !s.Connected {
		return fmt.Errorf("connection failed")
	}
	if len(p.statuses) > 0 {
		status, ok := s.Meta["status"].(http.Int)
		if !ok || !slices.Contains(p.statuses, status.String()) {
			return &ping.CheckError{Kind: "status", Err: fmt.Errorf("HTTP status %d (expected %s)", status, strings.Join(p.statuses, ","))}
		}
	}
	if p.maxTime > 0 && s.Duration > p.maxTime {
		return &ping.CheckError{Kind: "max_time", Err: fmt.Errorf("duration %s exceeds %s", s.Duration, p.maxTime)}
	}
	if p.certDays > 0 && time.Until(s.CertExpiry) < time.Duration(p.certDays)*24*time.Hour {
		return &ping.CheckError{Kind: "cert", Err: fmt.Errorf("certificate has less than %d days remaining", p.certDays)}
	}
	return nil
}
