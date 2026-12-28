//go:build linux

package atx

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ATXController 通过GPIO控制ATX电源/重启按钮并读取LED状态
type ATXController struct {
	mu          sync.Mutex
	powerPin    int
	resetPin    int
	ledPowerPin int
	ledHddPin   int
	chip        string
}

func NewATXController(chip string, powerPin, resetPin, ledPowerPin, ledHddPin int) (*ATXController, error) {
	a := &ATXController{
		powerPin:    powerPin,
		resetPin:    resetPin,
		ledPowerPin: ledPowerPin,
		ledHddPin:   ledHddPin,
		chip:        chip,
	}

	// 导出GPIO引脚
	for _, pin := range []int{powerPin, resetPin} {
		if err := a.exportGPIO(pin, "out"); err != nil {
			return nil, fmt.Errorf("export output GPIO %d: %w", pin, err)
		}
		// 确保初始状态为高电平（不按下）
		a.writeGPIO(pin, 1)
	}
	for _, pin := range []int{ledPowerPin, ledHddPin} {
		if err := a.exportGPIO(pin, "in"); err != nil {
			return nil, fmt.Errorf("export input GPIO %d: %w", pin, err)
		}
	}

	return a, nil
}

func (a *ATXController) exportGPIO(pin int, direction string) error {
	gpioPath := fmt.Sprintf("/sys/class/gpio/gpio%d", pin)
	if _, err := os.Stat(gpioPath); os.IsNotExist(err) {
		if err := os.WriteFile("/sys/class/gpio/export", []byte(strconv.Itoa(pin)), 0644); err != nil {
			return err
		}
		// 等待sysfs节点创建
		time.Sleep(100 * time.Millisecond)
	}
	return os.WriteFile(gpioPath+"/direction", []byte(direction), 0644)
}

func (a *ATXController) writeGPIO(pin int, value int) error {
	path := fmt.Sprintf("/sys/class/gpio/gpio%d/value", pin)
	return os.WriteFile(path, []byte(strconv.Itoa(value)), 0644)
}

func (a *ATXController) readGPIO(pin int) (bool, error) {
	path := fmt.Sprintf("/sys/class/gpio/gpio%d/value", pin)
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(data)) == "1", nil
}

// pressButton 模拟按下按钮（拉低GPIO，等待，释放），加锁防止并发
func (a *ATXController) pressButton(pin int, duration time.Duration) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.writeGPIO(pin, 0); err != nil {
		return err
	}
	time.Sleep(duration)
	return a.writeGPIO(pin, 1)
}

// PowerShort 短按电源键（开机/软关机）
func (a *ATXController) PowerShort() error {
	go a.pressButton(a.powerPin, 500*time.Millisecond)
	return nil
}

// PowerLong 长按电源键（强制关机）
func (a *ATXController) PowerLong() error {
	go a.pressButton(a.powerPin, 5*time.Second)
	return nil
}

// Reset 按重启键
func (a *ATXController) Reset() error {
	go a.pressButton(a.resetPin, 500*time.Millisecond)
	return nil
}

// GetLEDState 获取电源LED和硬盘LED状态
func (a *ATXController) GetLEDState() (powerLED bool, hddLED bool, err error) {
	powerLED, err = a.readGPIO(a.ledPowerPin)
	if err != nil {
		return
	}
	hddLED, err = a.readGPIO(a.ledHddPin)
	return
}

// Close 清理GPIO导出
func (a *ATXController) Close() error {
	for _, pin := range []int{a.powerPin, a.resetPin, a.ledPowerPin, a.ledHddPin} {
		os.WriteFile("/sys/class/gpio/unexport", []byte(strconv.Itoa(pin)), 0644)
	}
	return nil
}
