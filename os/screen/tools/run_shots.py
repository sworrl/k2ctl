#!/usr/bin/env python3
"""Starts the fake printer, runs the desktop build's screenshot walk, stops the fake. Then a
second, short run against `fake_printer.py --done` (finished job at 100 %, k2core faults,
SIGCONT repaint), a third against the plain fake for the idle power-down (`--case sleep`,
no screenshots), a fourth against `--idle` for Heat & unclog (`--case unclog`: every button
tapped and checked at the fake k2core), and a fifth against `--idle` for the hand-clearing
guide (`--case guide`), and a sixth against `--emptyhead` (`--case emptyhead`: k2core's
empty-toolhead pause, Load and resume tapped and checked). Extra arguments go to fake_printer.py (e.g. --no-k2core)."""
import subprocess, sys, time


def run(fake_args, sim_args):
    fake = subprocess.Popen([sys.executable, "tools/fake_printer.py", "--samples", "tools/samples",
                             "--moon", "17125", "--k2ctl", "18085"] + fake_args,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    time.sleep(2)
    r = subprocess.run(["./build/sim/k2screen-sim", "--moonraker", "127.0.0.1:17125",
                        "--k2ctl", "127.0.0.1:18085", "--camera", "127.0.0.1:18000", "--shots", "shots"] + sim_args)
    fake.kill()
    calls = [l for l in fake.stdout.read().splitlines() if l.startswith("call ")]
    print("fake printer received:", *calls, sep="\n  ")
    return r.returncode


rc = run(sys.argv[1:], [])
if "--no-k2core" not in sys.argv:
    rc = run(sys.argv[1:], ["--case", "sleep"]) or rc
    rc = run(sys.argv[1:] + ["--done"], ["--case", "done"]) or rc
    rc = run(sys.argv[1:] + ["--idle"], ["--case", "unclog"]) or rc
    rc = run(sys.argv[1:] + ["--idle"], ["--case", "guide"]) or rc
    rc = run(sys.argv[1:] + ["--emptyhead"], ["--case", "emptyhead"]) or rc
sys.exit(rc)
