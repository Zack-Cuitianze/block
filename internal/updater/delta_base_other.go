//go:build !darwin

package updater

func pinMacDeltaBase(dataDir, bundle string)          {}
func (deltaBases) addRunningMacBundle(dataDir string) {}
