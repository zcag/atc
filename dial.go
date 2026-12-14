package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zcag/atc/internal/client"
)

func dialCmd(args []string) error {
	c := client.Load()
	if len(args) == 0 || args[0] == "ls" {
		open, err := c.Dials()
		if err != nil {
			return err
		}
		if len(open) == 0 {
			fmt.Println("No open calls.")
		}
		for _, o := range open {
			kind := "callee"
			if o.Guest {
				kind = "guest"
			}
			fmt.Printf("%s\t+%s\t%s\t%s\n", o.Name, o.Number, kind, o.Brief)
		}
		return nil
	}
	if args[0] == "done" {
		if len(args) != 2 {
			return usageErr("dial")
		}
		if _, err := c.Dial(map[string]any{"op": "done", "name": args[1]}); err != nil {
			return err
		}
		fmt.Printf("Closed: %s's number rings out again unless they are a guest; the brief is kept in their calls/.\n", args[1])
		return nil
	}
	req := map[string]any{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		flag, v, inline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		val := func() (string, error) {
			if inline {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case !strings.HasPrefix(a, "-"):
			to, _ := req["to"].(string)
			req["to"] = to + a
		case flag == "name" || flag == "called" || flag == "reason" || flag == "brief":
			var x string
			if x, err = val(); err == nil && flag == "brief" && x == "-" {
				b, rerr := io.ReadAll(os.Stdin)
				x, err = string(b), rerr
			}
			req[flag] = x
		case flag == "r":
			req["reason"], err = val()
		case flag == "whatsapp":
			req["via"] = "whatsapp"
		default:
			return fmt.Errorf("unknown argument %s (atc dial -h)", a)
		}
		if err != nil {
			return err
		}
	}
	if req["to"] == nil {
		return usageErr("dial")
	}
	live, _ := c.Live()
	req["from"] = client.From(live, client.Sign{Report: true})
	r, err := c.Dial(req)
	if err != nil {
		return err
	}
	fmt.Printf("Calling %s. The guests' conversation talks to them with the brief in %s, and reports back to you.\n", r.Name, r.Brief)
	return nil
}
