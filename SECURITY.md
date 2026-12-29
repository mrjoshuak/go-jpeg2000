# Security Policy

## Supported Versions

Security fixes are made to the latest release. [DEFECTS.md](DEFECTS.md) lists each
security defect by the releases that have it.

## Reporting a Vulnerability

We take security seriously. If you discover a security vulnerability in go-jpeg2000, please report it responsibly.

### How to Report

**Please do not report security vulnerabilities through public GitHub issues.**

Instead, please use GitHub's private vulnerability reporting feature:

1. Go to the [Security tab](../../security) of this repository
2. Click "Report a vulnerability"
3. Fill out the form with details about the vulnerability

### What to Include

When reporting a vulnerability, please include:

- A description of the vulnerability
- Steps to reproduce the issue
- Potential impact of the vulnerability
- Any suggested fixes (if you have them)

### What counts

A crafted or damaged input that makes the library panic, hang, or use memory
or time out of proportion to its bytes is a security defect. A fix is
published when it exists; until then the defect is listed in
[DEFECTS.md](DEFECTS.md) by its title alone. Reporters are credited in the
advisory unless they ask not to be.

## Scope

This security policy applies to the go-jpeg2000 library code. Issues in the JPEG 2000 specification (ISO/IEC 15444) should be reported to the appropriate standards body.
