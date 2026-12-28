package config

import (
	"crypto/rand"
	"encoding/hex"
	"log"
	"os"

	"gopkg.in/yaml.v3"
)

type ATXConfig struct {
	Enabled     bool   `yaml:"enabled"`
	PowerPin    int    `yaml:"power_pin"`
	ResetPin    int    `yaml:"reset_pin"`
	LEDPowerPin int    `yaml:"led_power_pin"`
	LEDHddPin   int    `yaml:"led_hdd_pin"`
	Chip        string `yaml:"chip"`
}

type StorageConfig struct {
	MountMode       string `yaml:"mount_mode"` // "online" | "local" | "both"
	GadgetLun       string `yaml:"gadget_lun"`
	SharedGadgetLun string `yaml:"shared_gadget_lun"`
	ISODir          string `yaml:"iso_dir"`
	MaxUploadSize   int64  `yaml:"max_upload_size"`
}

type Config struct {
	Listen          string        `yaml:"listen"`
	MDNSHostname    string        `yaml:"mdns_hostname"`
	VideoDevice     string        `yaml:"video_device"`
	AudioDevice     string        `yaml:"audio_device"`
	VideoWidth      int           `yaml:"video_width"`
	VideoHeight     int           `yaml:"video_height"`
	VideoFPS        int           `yaml:"video_fps"`
	EncoderThreads  int           `yaml:"encoder_threads"` // 0 = auto (3)
	HIDKeyboard     string        `yaml:"hid_keyboard"`
	HIDMouse        string        `yaml:"hid_mouse"`
	MouseAbsolute   bool          `yaml:"mouse_absolute"`
	JWTSecret       string        `yaml:"jwt_secret"`
	UsersFile       string        `yaml:"users_file"`
	DefaultUser     string        `yaml:"default_user"`
	DefaultPassword string        `yaml:"default_password"`
	ATX             ATXConfig     `yaml:"atx"`
	Storage         StorageConfig `yaml:"storage"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		Listen:        ":8080",
		MDNSHostname:  "slimkvm",
		VideoDevice:   "/dev/video0",
		VideoWidth:    1920,
		VideoHeight:   1080,
		VideoFPS:      30,
		EncoderThreads: 0, // 0 = auto (3)
		HIDKeyboard:   "/dev/hidg0",
		HIDMouse:      "/dev/hidg1",
		MouseAbsolute: true,
		JWTSecret:     "change-me",
		UsersFile:       "users.json",
		DefaultUser:     "admin",
		DefaultPassword: "admin",
		ATX: ATXConfig{
			Enabled: true,
		},
		Storage: StorageConfig{
			MountMode:     "online",
			MaxUploadSize: 10 * 1024 * 1024 * 1024,
		},
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	switch cfg.Storage.MountMode {
	case "online", "local", "both":
	case "":
		cfg.Storage.MountMode = "online"
	default:
		log.Printf("警告: 未知的 storage.mount_mode=%q，回退到 online", cfg.Storage.MountMode)
		cfg.Storage.MountMode = "online"
	}

	if cfg.JWTSecret == "change-me" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		cfg.JWTSecret = hex.EncodeToString(b)
		log.Println("警告: jwt_secret未配置，已自动生成随机密钥（重启后所有token将失效）")
	}

	return cfg, nil
}
