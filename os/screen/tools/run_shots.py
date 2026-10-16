#!/usr/bin/env python3
"""Starts the fake printer, runs the desktop build's screenshot walk, stops the fake.
Extra arguments go to fake_printer.py (e.g. --no-k2core)."""
import subprocess, sys, time

fake = subprocess.Popen([sys.executable, "tools/fake_printer.py", "--samples", "tools/samples",
                         "--moon", "17125", "--k2ctl", "18085"] + sys.argv[1:],
                        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
time.sleep(2)
r = subprocess.run(["./build/sim/k2screen-sim", "--moonraker", "127.0.0.1:17125",
                    "--k2ctl", "127.0.0.1:18085", "--camera", "127.0.0.1:18000", "--shots", "shots"])
fake.kill()
calls = [l for l in fake.stdout.read().splitlines() if l.startswith("call ")]
print("fake printer received:", *calls, sep="\n  ")
sys.exit(r.returncode)
