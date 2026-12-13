# Security policy

Zunft is vibe coded and has not been tested in production ([README](README.md)). It is built to hold credentials and to keep internal code inside an organisation, so security reports are welcome.

## Reporting a vulnerability

Please don't open a public issue. Report it privately through GitHub: the repository's **Security** tab → **Report a vulnerability**. Say what you found, how to reproduce it, and what an attacker could do with it.

There is no bug bounty and no guaranteed response time.

## What matters most

- ways around the egress checks ([egress review](https://zunft-org.github.io/zunft/project/egress-review/) lists the bypasses already tried),
- a run escaping its sandbox, or reaching anything but Zunft,
- a run or a repository getting hold of write credentials, or Zunft's own secrets,
- the outbox writing to GitHub or a git remote without an ack,
- memory crossing scopes: someone reading another person's personal entries, or agents using unreviewed ones.

## Supported versions

Only the latest commit on `main`.
