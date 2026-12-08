package main

import (
	"log"

	"github.com/tonyflux/pkp/internal/update"
)

func holdUpdateInstallLock() (func(), error) { return update.HoldInstallLock() }

func runInstallBusyNotice() bool { return false }

func notifyUpdateInstallInProgress() {
	log.Println(update.ErrInstallInProgress)
}
