#!/usr/bin/env bash
# Runs the tests with frames as DMA-BUFs on a Linux without a GPU: Chromium draws
# with Mesa's software driver on the kernel's virtual device vgem, and the helper
# and ggfx use Mesa's Vulkan in software.
#
# Needs root for the device, and Ubuntu's packages gcc weston libegl1 libgles2
# libgl1-mesa-dri mesa-vulkan-drivers, and linux-modules-extra-$(uname -r) where
# the kernel comes without vgem.
set -euo pipefail
cd "$(dirname "$0")/.."

sudo modprobe vgem
sudo modprobe udmabuf 2>/dev/null || true # may be built in
udevadm settle # which sets the permissions of the new devices
sudo chmod a+rw /dev/udmabuf /dev/dri/*
for card in /sys/class/drm/card[0-9]; do
  [ "$(basename "$(readlink "$card/device")")" = vgem ] && device=/dev/dri/$(basename "$card")
done

tmp=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null; rm -rf "$tmp"' EXIT

# Mesa's software driver exports its buffers for reading only, and its Vulkan maps
# them for writing too.
cat > "$tmp/rdwr.c" <<'C'
#define _GNU_SOURCE
#include <dlfcn.h>
#include <fcntl.h>
#include <stdarg.h>
#include <sys/ioctl.h>
struct prime { unsigned handle, flags; int fd; }; // struct drm_prime_handle
int ioctl(int fd, unsigned long request, ...) {
  static int (*next)(int, unsigned long, void *);
  if (!next) next = dlsym(RTLD_NEXT, "ioctl");
  va_list l;
  va_start(l, request);
  void *p = va_arg(l, void *);
  va_end(l);
  if (request == _IOWR('d', 0x2d, struct prime)) ((struct prime *)p)->flags |= O_RDWR;
  return next(fd, request, p);
}
C
gcc -shared -fPIC -o "$tmp/rdwr.so" "$tmp/rdwr.c" -ldl

export XDG_RUNTIME_DIR=$tmp WAYLAND_DISPLAY=ggcef
unset DISPLAY
WAYLAND_DISPLAY='' weston --backend=headless --renderer=gl --socket=ggcef --idle-time=0 --width=1600 --height=1200 >"$tmp/weston.log" 2>&1 &
for _ in $(seq 50); do [ -S "$tmp/ggcef" ] && break; sleep 0.1; done
[ -S "$tmp/ggcef" ] || { cat "$tmp/weston.log"; exit 1; }

go test -c -tags ggfxzig -o "$tmp/ggcef.test" .
go test -c -tags ggfxzig -o "$tmp/webview.test" ./webview
export GGCEF_APP=${GGCEF_APP:-$PWD/zig-out/ggcef}
export GGCEF_SOFTWARE_TEXTURES=1 GGCEF_TEST_TEXTURES=1 LD_PRELOAD=$tmp/rdwr.so
export GGCEF_TEST_ARGS="--ozone-platform=wayland --use-angle=gles-egl --ignore-gpu-blocklist --render-node-override=$device"
"$tmp/ggcef.test" -test.parallel 4 -test.timeout 5m
cd webview && "$tmp/webview.test" -test.parallel 4 -test.timeout 5m
