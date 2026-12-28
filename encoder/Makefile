CC ?= arm-linux-gnueabihf-gcc
SYSROOT ?=
CFLAGS ?= -O3 -mcpu=cortex-a7 -mfpu=neon-vfpv4 -mfloat-abi=hard -ffast-math -Wall
LDFLAGS ?= -lturbojpeg -lx264 -lpthread -lm

ifneq ($(SYSROOT),)
CFLAGS += --sysroot=$(SYSROOT)
LDFLAGS += --sysroot=$(SYSROOT)
endif

OUT ?= ../bin/slimkvm-h264

.PHONY: all clean

all: $(OUT)

$(OUT): slimkvm-h264.c
	@mkdir -p $(dir $(OUT))
	$(CC) $(CFLAGS) -o $(OUT) slimkvm-h264.c $(LDFLAGS)

clean:
	rm -f $(OUT)
