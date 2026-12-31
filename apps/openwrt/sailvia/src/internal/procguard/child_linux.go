package procguard

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// Arm makes the kernel stop an owned child if its creating thread exits.
func Arm(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// ArmDNSWorker starts an unprivileged worker even when procd runs Sailvia as
// root. Go sets the credentials before Pdeathsig; a later uid/gid drop in
// dnsmasq would clear the kernel's parent-exit signal.
func ArmDNSWorker(cmd *exec.Cmd) error {
	Arm(cmd)
	if os.Geteuid() != 0 {
		return nil
	}
	account, err := user.Lookup("nobody")
	if err != nil {
		return errors.New("missing unprivileged dnsmasq account")
	}
	uid, uerr := strconv.ParseUint(account.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(account.Gid, 10, 32)
	if uerr != nil || gerr != nil || uid == 0 || gid == 0 {
		return errors.New("invalid unprivileged dnsmasq account")
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	return nil
}
