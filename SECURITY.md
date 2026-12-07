# Security

The registry holds the images you deploy, the passwords and access tokens
that can change them, and keys for your storage, so security reports are
very welcome.

## Reporting a vulnerability

Please report it privately through GitHub: open the
[**Security** tab](https://github.com/ownlabs-dev/dockerregistry/security) of
this repository and choose **Report a vulnerability**. The report stays
private between you and the maintainers.

**Please do not open a public issue, pull request or discussion** for a
vulnerability, and do not test against servers you do not run yourself.

Helpful to include:

- the version (`dockerregistry version` or the image tag), the storage (a
  directory, S3 or SFTP) and the database (SQLite or Postgres);
- what an attacker can do and what they need for it (network access only, a
  pull-only account, an access token, …);
- steps to reproduce, ideally against a local test setup
  ([CONTRIBUTING.md](CONTRIBUTING.md#run-it-locally)), or a proof of
  concept;
- whether and when you plan to publish.

You get an answer as soon as the maintainer can look at it. Fixed issues
are published as a GitHub security advisory with the release that fixes
them, with credit to you if you want it.

## Supported versions

Only the **latest release** gets security fixes.

## Bounty

This is a small open source project without a bug bounty; there is no
payment for reports.
