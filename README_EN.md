# AirShutter

[简体中文](README.md) | **English**

**Cable-free Camera Shutter Counter over Wi-Fi (Open-source, Free, Single Binary)**

> 🌐 **Official Web Portal**: [https://www.minilove.cc/](https://www.minilove.cc/)  
> All-brand camera shutter lookup, Canon Wi-Fi wireless checker, local browser EXIF shutter reader (Sony / Fujifilm / Nikon / Canon EOS R), shutter lifespan card & CMOS dust/hot-pixel inspector.

AirShutter is built for Canon cameras that **do not write shutter actuation counts into photo EXIF metadata** and normally require a USB data cable to check. **No photo shooting or image upload is required** — AirShutter connects directly to your camera over its built-in Wi-Fi (PTP/IP ISO-15740) in strict read-only mode to read the real shutter and mirror actuation counters. Zero CGO dependencies, single executable for Windows / macOS / Linux.

---

## Supported & Compatible Cameras

> Starting around DIGIC 6/7/8, Canon stopped storing shutter counts in photo EXIF, so "upload a photo to check shutter count" websites do not work on these models. If your camera has built-in Wi-Fi, you can probe and read it wirelessly with AirShutter (newer DIGIC X bodies such as R5/R6 II/R8 should be tested with `probe` first).

| Category | Models | Status | Notes |
| :--- | :--- | :--- | :--- |
| **Hardware Verified** | **Canon EOS 77D** (Firmware `3-1.0.2`, DIGIC 7) | ✅ **Verified** | Shutter (`0x1001`) + Mirror (`0x100B`) verified with multi-shot diff (`+15` / `+11`) |
| **Entry / Mid DSLRs** | 750D, 760D, 800D, 850D, 200D (SL2), 200D II (SL3), 1500D, 3000D | 🧪 Likely Compatible | Full 24-bit counter decoding (supports > 65,535 actuations up to 16.7M) |
| **Enthusiast / Pro DSLRs** | 70D, 80D, 90D, 6D, 6D Mark II, 5D Mark IV | 🧪 Likely Compatible | 5D4 addresses confirmed; 6D / 70D (DIGIC 5+) includes automatic `0xD1AC` fallback |
| **Mirrorless (M / EOS R)** | M5, M6, M6 II, M50, M50 II, M100, M200, EOS R (1st gen) | 🧪 Community Testing | Mirrorless bodies automatically hide mirror count & Live View ratio |
| **Newer EOS R Bodies** | R5, R6, R6 II, R7, R8, R10, R50, R100, RP, R3 | ℹ️ Stored in EXIF | Straight-out-of-camera JPG / CR3 `CameraInfo` already embeds total exposure count |
| **Not Supported** | Non-Wi-Fi older bodies (5D3, 700D, 60D) & other brands | — Unsupported | No built-in Wi-Fi; use traditional USB tools |

> Owners of compatible models are welcome to export a sanitized report via `--dump-log` and open a GitHub Issue to upgrade the status to ✅ Verified!

---

## Hardware Safety Statement

Canon's `0x9052` / `0x9053` factory channel also accepts dangerous write commands (`MonWrite`, `FA_SetProperty`, `FA_SetCalendar`), and malformed payloads can trigger `Err 70`. **AirShutter enforces strict read-only safeguards:**

1. **Strict Read-Only Allowlist**: Only `MonOpen`, `MonReadAndGetData`, and `MonClose` are permitted. Any other command is rejected before any packet is sent (verified by unit tests in `pkg/canon/factory.go`).
2. **Zero Writes / Zero Blind Sweeps**: No write, calibration, or unknown-opcode brute-forcing exists anywhere in the codebase.
3. **Graceful Teardown**: `MonClose` and `CloseSession` are always attempted via `defer`, whether a read succeeds or times out.

---

## Quick Start

### 1. Canon Camera Wi-Fi Setup (5 Steps)
1. Open the camera menu and enter **Wi-Fi Function** (you will see previously connected devices first) → tap the **right arrow** on the screen to enter the new-device menu → select the **Laptop icon** (Connect to computer).
2. Tap **Register a device for connection**.
3. Select the **same router Wi-Fi** your computer is connected to and enter the password.
4. Tap **Start pairing devices → OK**.
5. Once the camera shows **"Connecting to computer / Start EOS Utility on computer"**, run AirShutter on your computer (note: the camera exits pairing after ~1–2 minutes of inactivity to save power, so open AirShutter first).

### 2. Local Web UI (Recommended · v0.4.2 Full Inspection)
Double-click `airshutter` (or `airshutter.exe` on Windows) to open the bilingual local Web UI in your browser:
- Click **Auto Scan Camera** (passive mDNS discovery, no Err 11) → **Full Wi-Fi Inspect**;
- Reads **Shutter Count (`0x1001`, full 24-bit decoding for high-mileage bodies > 65,535 up to 16.7M)**, **Mirror Count (`0x100B`) + estimated Live View / Video %**, **Extended Total Counter (`0x1015`)**, **Historical Error Log Anti-Tamper Check (`0x1198`)**, **Attached Lens Model**, **Temperature / Battery / SD Card Slot**, automatic `0xD1AC` fallback for DIGIC 5+ (`6D / 70D`), plus an on-screen **Verify Full Serial** toggle for bottom-sticker checking;
- Export a **PNG Verification Card** (with masked serial for safe public sharing).

### 3. CLI Mode
```bash
# 1) Safe standard PTP probe only (never touches factory opcodes)
./airshutter probe --ip 192.168.31.7 --dump-log probe.txt

# 2) Full read-only inspection (auto-discovers IP; reads counters, lens, SD card, error log)
./airshutter inspect --dump-log inspect.txt

# 3) Interactive 5-shot differential verification
./airshutter read --ip 192.168.31.7 --verify-diff --dump-log verify.txt
```

---

## References
- [mvisonneau/openshuttercounter](https://github.com/mvisonneau/openshuttercounter) (`docs/PROTOCOL.md` & `pkg/manufacturers/canon`, MIT License)
- CIPA DC-005-2005 (PTP/IP)
