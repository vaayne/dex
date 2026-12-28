package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vaayne/dex/internal/account"
)

func enrollAccount(ctx context.Context, args []string) error {
	f := flags("account enroll")
	dir := f.String("data-dir", "", "Offline Dex data directory to enroll")
	if err := parse(f, args); err != nil {
		return err
	}
	if *dir == "" {
		return fmt.Errorf("%w: --data-dir is required", errUsage)
	}

	// Send credentials to the local operator's terminal, outside redirected
	// stdout and stderr. Do not initialize a directory without that channel.
	terminal, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return errors.New("account enrollment requires a private terminal")
	}
	defer terminal.Close()
	stop := context.AfterFunc(ctx, func() { _ = terminal.Close() })
	defer stop()

	token, err := account.Initialize(ctx, *dir, func(recovery string) error {
		if _, err := fmt.Fprintf(terminal, "Recovery code: %s\nSave this code in your private vault. Type saved to enroll: ", recovery); err != nil {
			return err
		}
		answer, err := bufio.NewReader(terminal).ReadString('\n')
		if err != nil {
			return err
		}
		if strings.TrimSpace(answer) != "saved" {
			return errors.New("account enrollment cancelled")
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(terminal, "Account access token: %s\nSave this token in your private vault, then start Dex and sign in.\n", token)
	return err
}
