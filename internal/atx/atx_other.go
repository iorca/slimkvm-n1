//go:build !linux

package atx

import "fmt"

type ATXController struct{}

func NewATXController(chip string, powerPin, resetPin, ledPowerPin, ledHddPin int) (*ATXController, error) {
	return nil, fmt.Errorf("ATX GPIO not supported on this platform")
}

func (a *ATXController) PowerShort() error          { return fmt.Errorf("not supported") }
func (a *ATXController) PowerLong() error           { return fmt.Errorf("not supported") }
func (a *ATXController) Reset() error               { return fmt.Errorf("not supported") }
func (a *ATXController) GetLEDState() (bool, bool, error) { return false, false, fmt.Errorf("not supported") }
func (a *ATXController) Close() error               { return nil }
