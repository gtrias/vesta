# mactrial test data

Used by `scripts/mactrial_test.go`. Nothing here was captured from a real Mac.

- `raw/` is what step 1 of `scripts/mactrial.sh` reads from the Mac's tools (`sw_vers`, `sysctl`, `vm_stat`, `ioreg`,
  `macmon`, `system_profiler`), written by hand in the formats those tools print, with invented identifying values (serial
  `C02FAKE0SER1`, hardware UUID `1111...`, provisioning UDID `00008112-0001AAAA0000BBBB`, a MAC address) that the
  sanitizer must remove. `engine.log` is llama.cpp's log lines the fake engine writes for step 4.
- `golden/` is what the script keeps of `raw/` (`$T/fixtures`): the test compares it byte for byte.
- `shims/` are fakes for `vesta`, `launchctl`, `ssh`, `tailscale` and the macOS tools, put first on the PATH. They are
  here to exercise the script's own logic. That the real tools print what they print is what the first run on a real Mac
  finds out; its sanitized `$T/fixtures` then replace `raw/` and `golden/`'s hand-written values (and the fixtures in
  `internal/telemetry`).
