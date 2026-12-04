package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

var openTerminal = func() (io.ReadWriteCloser, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

func terminalAttached() bool {
	tty, err := openTerminal()
	if err != nil {
		return false
	}
	_ = tty.Close()
	return true
}

var (
	errNoTerminal = errors.New("no controlling terminal")
	errNoAnswer   = errors.New("no answer on the controlling terminal")
	errMismatch   = errors.New("the id typed on the terminal does not match")
)

func readRetype(prompt, want string) error {
	tty, err := openTerminal()
	if err != nil {
		return errNoTerminal
	}
	defer tty.Close()
	fmt.Fprint(tty, prompt)
	line, err := bufio.NewReader(tty).ReadString('\n')
	if err != nil && line == "" {
		return errNoAnswer
	}
	if strings.TrimSpace(line) != want {
		return errMismatch
	}
	return nil
}

func retypeOnTerminal(prompt, want, nothing string) error {
	switch err := readRetype(prompt, want); err {
	case nil:
		return nil
	case errNoTerminal:
		return fmt.Errorf("no controlling terminal: %s; answer from your own terminal", nothing)
	case errNoAnswer:
		return fmt.Errorf("no answer on the controlling terminal: %s", nothing)
	default:
		return fmt.Errorf("the id typed on the terminal is not %s: %s", want, nothing)
	}
}

func confirmOnTerminal(id, state, typ string) error {
	switch err := readRetype(fmt.Sprintf("Recording the operator's word on %s (%s, type %s). Type the item id to confirm: ", id, state, typ), id); err {
	case nil:
		return nil
	case errNoTerminal:
		return errors.New("no controlling terminal: the operator records from their own terminal")
	case errNoAnswer:
		return errors.New("no answer on the controlling terminal: nothing recorded")
	default:
		return fmt.Errorf("the id typed on the terminal is not %s: nothing recorded", id)
	}
}
