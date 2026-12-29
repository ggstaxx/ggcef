# Platforms

`zig build` makes the helper for this computer, or with `-Dtarget` for another,
once `scripts/fetch-cef.sh <platform>` has fetched its CEF. A bundle for macOS can
only be made on macOS, where it is signed.

| `-Dtarget` | platform |
|---|---|
| `aarch64-macos`, `x86_64-macos` | `macosarm64`, `macosx64` |
| `aarch64-linux-gnu`, `x86_64-linux-gnu` | `linuxarm64`, `linux64` |
| `aarch64-windows-gnu`, `x86_64-windows-gnu` | `windowsarm64`, `windows64` |

What is installed has to stay together: `ggcef.app` on macOS, elsewhere the
directory `ggcef`.

## Frames on the GPU

| | the helper needs | ggfx, for `webview`, needs |
|---|---|---|
| macOS | | |
| Windows | Direct3D 11.4 | the same GPU as the helper |
| Linux | Vulkan 1.1 with `VK_EXT_image_drm_format_modifier` | its Vulkan driver, `-tags ggfxzig`, and a window before `webview.New` |

Without these, or without a GPU, frames go through memory, which costs more the
larger they are.

The first view that wants textures has the helper try them with a page nobody
sees. Where Chromium has a GPU but can share nothing from it, that takes three
seconds before frames go through memory.

The tests have them made in software: on Windows by WARP, as in
`.github/workflows/test.yml`, and on Linux by `scripts/test-textures-linux.sh`.

## macOS

The Metal of a virtual Mac may lack what Chromium needs, which then ends after its
GPU process has failed a few times. Start it with `--disable-gpu` in `Options.Args`.

## Linux

CEF needs the libraries of a desktop: NSS, ATK, CUPS, GBM, ALSA, Pango and those of
X11. The workflow in `.github/workflows/test.yml` lists the packages on Ubuntu.

No display is needed. Without one Chromium paints without a GPU.

Pages are kept in a sandbox made of user namespaces. Containers often forbid these,
and Ubuntu since 23.10 allows them only to programs with an AppArmor profile, which
the installer of an application has to add:

    abi <abi/4.0>,
    include <tunables/global>
    profile ggcef /opt/yourapp/ggcef/ggcef flags=(unconfined) {
      userns,
    }

`Options.NoSandbox` does without. A page that breaks Chromium's renderer then has
all that the user has.

`fetch-cef.sh` strips `libcef.so`, which is 2.5 GB with its symbols. For another
platform's it needs `llvm-strip`, or one named in `STRIP`.

## Windows

`ggcef.exe` is CEF's `bootstrap.exe`, which sets up the sandbox and runs
`ggcef.dll`, which is the helper. The two names have to match.

A user who has set the wheel to scroll one screen at a time is scrolled to the end
of a page: CEF applies the setting to what it is told to scroll, whatever that is.
