//go:build !darwin

package updater

import (
	"context"
	"errors"
)

func isReadOnlyVolume(string) bool {
	return false
}

func extractMacAppZip(context.Context, string, string) (string, error) {
	return "", errors.New("macOS app bundle extraction is only supported on darwin")
}

func swapMacAppBundle(string, string) (string, error) {
	return "", errors.New("macOS app bundle swap is only supported on darwin")
}

func rollbackMacAppBundle(string, string) error {
	return errors.New("macOS app bundle rollback is only supported on darwin")
}

func relaunchMacApp(string, int, string) error {
	return errors.New("macOS app relaunch is only supported on darwin")
}
