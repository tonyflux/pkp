//go:build !windows && !darwin

package main

func holdUpdateInstallLock() (func(), error) { return func() {}, nil }

func runInstallBusyNotice() bool { return false }

func notifyUpdateInstallInProgress() {}
