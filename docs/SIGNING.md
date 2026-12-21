# Release signing

Two separate signatures are used. Both run on every build when their secrets are set, and builds without them still work.

## 1. Update key (needed for automatic updates, free)
1. Run `go run ./tools/release keygen` on your own PC.
2. In GitHub: Settings, Secrets and variables, Actions.
   - Add the first value as a **secret** named `MAGIS_UPDATE_KEY`.
   - Add the second value as a **variable** named `MAGIS_UPDATE_PUBKEY`.
3. Keep an offline copy of the secret. If it is lost, installed apps cannot auto-update to later releases and people must install by hand once.

To replace the key, set `MAGIS_UPDATE_PUBKEY` to `old,new`, release once signed with the old key, then switch the secret to the new key for the next release.

Apps only install a release that is signed by a listed key, matches its SHA-256 and is newer than the installed version. A release that fails to start is rolled back.

## 2. Windows code signing (removes the unknown publisher warning, paid)
The workflow supports Microsoft Azure Artifact Signing. After Microsoft verifies your identity, create a signing account and a Public Trust certificate profile, then add:
- Secrets: `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`
- Variables: `SIGNING_ENDPOINT`, `SIGNING_ACCOUNT`, `SIGNING_PROFILE`

The app registration needs the certificate profile signer role on that profile. SmartScreen reputation can still take time to build after signing.

## 3. Reserved names (optional, free)
Create your identity in Settings, choose Copy full key, and add it as a **variable** named `MAGIS_OFFICIAL_KEYS`. Later builds then refuse other people who call themselves magis, magisbridge or magismods, and your identity can hide public listings for everyone. Back up the identity first. If it is lost, replace the variable and release again.
