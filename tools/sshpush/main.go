// Command sshpush is a small lab helper: it logs into a peer over SSH with a
// password, optionally installs a public key, and runs one command.
//
// It exists because the Windows lab hosts are reached from a machine that has
// no sshpass/plink and cannot install Python wheels, while the repository
// already vendors golang.org/x/crypto. Passwords are only ever read from the
// command line or UD_SSH_PASSWORD; nothing is written to disk.
//
//	go run ./tools/sshpush -host 192.168.1.209 -user bemin -pass secret -cmd "ver"
//	go run ./tools/sshpush -host 192.168.1.209 -user bemin -pass secret -key ~/.ssh/id_ed25519.pub
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

func main() {
	host := flag.String("host", "", "target host[:port] (port defaults to 22)")
	user := flag.String("user", "", "SSH user")
	pass := flag.String("pass", os.Getenv("UD_SSH_PASSWORD"), "SSH password (or UD_SSH_PASSWORD)")
	keyFile := flag.String("key", "", "public key file to install in ~/.ssh/authorized_keys")
	cmd := flag.String("cmd", "", "command to run after login")
	timeout := flag.Duration("timeout", 25*time.Second, "dial+command timeout")
	flag.Parse()

	if *host == "" || *user == "" || *pass == "" {
		fmt.Fprintln(os.Stderr, "host, user and pass (or UD_SSH_PASSWORD) are required")
		os.Exit(2)
	}
	addr := *host
	if !strings.Contains(addr, ":") {
		addr += ":22"
	}
	cfg := &ssh.ClientConfig{
		User:            *user,
		Auth:            []ssh.AuthMethod{ssh.Password(*pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // lab LAN hosts
		Timeout:         *timeout,
	}
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial %s: %v\n", addr, err)
		os.Exit(1)
	}
	defer client.Close()

	if *keyFile != "" {
		pub, err := os.ReadFile(expandHome(*keyFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "read key: %v\n", err)
			os.Exit(1)
		}
		install := installCommand(strings.TrimSpace(string(pub)))
		if out, err := run(client, install, *timeout); err != nil {
			fmt.Fprintf(os.Stderr, "install key: %v\n%s\n", err, out)
			os.Exit(1)
		} else if out != "" {
			fmt.Print(out)
		}
		fmt.Println("key installed")
	}
	if *cmd != "" {
		out, err := run(client, *cmd, *timeout)
		fmt.Print(out)
		if err != nil {
			fmt.Fprintf(os.Stderr, "command failed: %v\n", err)
			os.Exit(1)
		}
	}
}

// installCommand builds a shell line that works on both POSIX shells and the
// default cmd.exe/PowerShell of OpenSSH-for-Windows.
func installCommand(pub string) string {
	posix := fmt.Sprintf(`mkdir -p ~/.ssh && chmod 700 ~/.ssh && `+
		`touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys && `+
		`grep -qF '%s' ~/.ssh/authorized_keys || echo '%s' >> ~/.ssh/authorized_keys`, pub, pub)
	windows := fmt.Sprintf(`powershell -NoProfile -Command "$d=Join-Path $env:USERPROFILE '.ssh';`+
		`New-Item -ItemType Directory -Force -Path $d | Out-Null;`+
		`$f=Join-Path $d 'authorized_keys';`+
		`if(!(Test-Path $f)){New-Item -ItemType File -Path $f | Out-Null};`+
		`if(-not (Select-String -Path $f -SimpleMatch '%s' -Quiet)){Add-Content -Path $f -Value '%s'};`+
		`Write-Output 'ok'"`, pub, pub)
	// Try POSIX first; fall back to the PowerShell variant when the target has
	// no POSIX shell (Windows OpenSSH defaults to cmd.exe).
	return fmt.Sprintf(`sh -c "%s" 2>/dev/null || %s`, escapeForSh(posix), windows)
}

func escapeForSh(s string) string {
	return strings.ReplaceAll(s, `"`, `\"`)
}

func run(c *ssh.Client, command string, timeout time.Duration) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	done := make(chan struct{}, 1)
	var b strings.Builder
	sess.Stdout = &b
	sess.Stderr = &b
	if err := sess.Start(command); err != nil {
		return "", err
	}
	go func() { _ = sess.Wait(); done <- struct{}{} }()
	select {
	case <-done:
		return b.String(), nil
	case <-time.After(timeout):
		_ = sess.Signal(ssh.SIGKILL)
		return b.String(), fmt.Errorf("timeout after %s", timeout)
	}
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return home + p[1:]
		}
	}
	return p
}
