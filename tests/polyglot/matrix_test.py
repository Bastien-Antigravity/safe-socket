#!/usr/bin/env python
# coding:utf-8
# cli:allow-print

"""
ESSENTIAL PROCESS:
End-to-end polyglot matrix test runner verifying socket interoperability across
Go server and Python, Rust, and C++ clients over an ephemeral loopback TCP port.

DATA FLOW:
1. Input: Compiled libsafesocket, Go matrix_server binary, and polyglot client harnesses.
2. Logic: Allocates an ephemeral loopback port, starts matrix_server, executes each
   client sequentially with explicit return-code checks, and tears down cleanly.
3. Output: Interoperability summary report and deterministic exit code (0 == all pass).

KEY PARAMETERS:
- ROOT_DIR: Repository root directory resolved relative to this script.
"""

from os import environ as osEnviron, getpgid as osGetpgid, killpg as osKillpg, setsid as osSetsid
from os.path import abspath as osPathAbspath, dirname as osPathDirname, join as osPathJoin
from signal import SIGTERM as signalSIGTERM
from socket import AF_INET as socketAF_INET, SOCK_STREAM as socketSOCK_STREAM, socket as socketCreate
from subprocess import (
    CompletedProcess as subprocessCompletedProcess,
    PIPE as subprocessPIPE,
    Popen as subprocessPopen,
    TimeoutExpired as subprocessTimeoutExpired,
    run as subprocessRun,
)
from sys import exit as sysExit, stderr as sysStderr
from time import sleep as timeSleep
from typing import Dict as typeDict, List as typeList, Optional as typeOptional, Tuple as typeTuple

# -----------------------------------------------------------------------------------------------

ROOT_DIR = osPathAbspath(osPathJoin(osPathDirname(__file__), "../.."))

# -----------------------------------------------------------------------------------------------


def allocate_ephemeral_addr() -> str:
    """Allocates an available loopback TCP host:port so concurrent runs never collide."""
    sock = socketCreate(socketAF_INET, socketSOCK_STREAM)
    try:
        sock.bind(("127.0.0.1", 0))
        host, port = sock.getsockname()
        return f"{host}:{port}"
    finally:
        sock.close()


# -----------------------------------------------------------------------------------------------


def run_step(
    *,
    cmd: typeList[str],
    cwd: typeOptional[str] = None,
    env_overrides: typeOptional[typeDict[str, str]] = None,
) -> subprocessCompletedProcess:
    """Executes a command synchronously without shell interpolation and returns CompletedProcess."""
    target_cwd = cwd if cwd else ROOT_DIR
    print(f"Executing: {' '.join(cmd)} (cwd={target_cwd})")
    full_env = dict(osEnviron)
    if env_overrides:
        full_env.update(env_overrides)
    return subprocessRun(cmd, cwd=target_cwd, capture_output=True, text=True, env=full_env, check=False)


# -----------------------------------------------------------------------------------------------


def main() -> None:
    """Builds polyglot artifacts, runs matrix_server + clients, and reports deterministic status."""
    print("--- Phase 1: Building ---")
    lib_dir = osPathAbspath(osPathJoin(ROOT_DIR, "safesock/libsafesocket"))
    matrix_bin = osPathJoin(ROOT_DIR, "matrix_server")

    for build_cmd in (
        ["make", "build-lib"],
        ["go", "build", "-o", matrix_bin, "./cmd/test/matrix_server"],
    ):
        res = run_step(cmd=build_cmd)
        if res.returncode != 0:
            sysStderr.write(f"Build step failed ({build_cmd}):\n{res.stdout}\n{res.stderr}\n")
            sysExit(1)

    has_cargo = run_step(cmd=["cargo", "--version"]).returncode == 0
    has_gpp = run_step(cmd=["g++", "--version"]).returncode == 0

    if has_cargo:
        res = run_step(
            cmd=["cargo", "build", "--example", "matrix_client"],
            cwd=osPathJoin(ROOT_DIR, "safesock/rust"),
        )
        if res.returncode != 0:
            sysStderr.write(f"Rust matrix_client build failed:\n{res.stdout}\n{res.stderr}\n")
            sysExit(1)

    if has_gpp:
        res = run_step(
            cmd=["make", "matrix_client"],
            cwd=osPathJoin(ROOT_DIR, "safesock/cpp/examples"),
        )
        if res.returncode != 0:
            sysStderr.write(f"C++ matrix_client build failed:\n{res.stdout}\n{res.stderr}\n")
            sysExit(1)

    addr = allocate_ephemeral_addr()
    print(f"\n--- Phase 2: Starting Server on {addr} ---")
    server_process = subprocessPopen(
        [matrix_bin, addr],
        cwd=ROOT_DIR,
        stdout=subprocessPIPE,
        stderr=subprocessPIPE,
        preexec_fn=osSetsid,
    )
    timeSleep(0.6)

    results: typeList[typeTuple[str, bool]] = []
    try:
        print("\n--- Phase 3: Python Client ---")
        py_result = run_step(cmd=["python3", "safesock/python/tests/matrix_client.py", addr])
        print(py_result.stdout)
        if py_result.stderr:
            sysStderr.write(py_result.stderr)
        results.append(("Python", py_result.returncode == 0))

        if has_cargo:
            print("\n--- Phase 4: Rust Client ---")
            rust_result = run_step(
                cmd=["cargo", "run", "--example", "matrix_client", "--", addr],
                cwd=osPathJoin(ROOT_DIR, "safesock/rust"),
            )
            print(rust_result.stdout)
            if rust_result.stderr:
                sysStderr.write(rust_result.stderr)
            results.append(("Rust", rust_result.returncode == 0))

        if has_gpp:
            print("\n--- Phase 5: C++ Client ---")
            cpp_env = {
                "DYLD_LIBRARY_PATH": lib_dir,
                "LD_LIBRARY_PATH": lib_dir,
            }
            cpp_result = run_step(
                cmd=["./matrix_client", addr],
                cwd=osPathJoin(ROOT_DIR, "safesock/cpp/examples"),
                env_overrides=cpp_env,
            )
            print(cpp_result.stdout)
            if cpp_result.stderr:
                sysStderr.write(cpp_result.stderr)
            results.append(("C++", cpp_result.returncode == 0))
    finally:
        print("\n--- Phase 6: Cleanup ---")
        try:
            osKillpg(osGetpgid(server_process.pid), signalSIGTERM)
            server_process.wait(timeout=3.0)
        except (OSError, subprocessTimeoutExpired) as cleanup_err:
            sysStderr.write(f"Matrix server teardown warning: {cleanup_err}\n")
        run_step(cmd=["rm", "-f", matrix_bin])

    print("\n--- INTEROPERABILITY MATRIX SUMMARY ---")
    all_success = True
    for lang, success in results:
        status = "PASSED" if success else "FAILED"
        print(f"{lang:10}: {status}")
        if not success:
            all_success = False

    if all_success:
        print("\nOVERALL STATUS: SUCCESS")
        sysExit(0)
    print("\nOVERALL STATUS: FAILURE")
    sysExit(1)


# -----------------------------------------------------------------------------------------------

if __name__ == "__main__":
    main()
