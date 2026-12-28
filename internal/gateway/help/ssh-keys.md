# SSH keys

Authorized public keys for the gateway. Every `git push` against the gateway runs over SSH; the agent must hold the private key matching one of these public keys.

## Key actions

- **Add a key**: paste the public key (one line, `ssh-ed25519 AAAA... name@host`) under **Add a public key** and click **Authorize key**. sshd reads the key file directly, so it works at once.
- **Remove a key**: the **Remove** button in the key table (type, SHA256 fingerprint, comment). Immediate, no grace period; sessions already connected stay connected.
- **Tell keys apart**: the comment at the end of the key line (`name@host`) shows in the table. Pushes are not attributed to a key in the audit log (sshd's own log has that), but adding or removing a key is recorded in [Events](/events) with its fingerprint. One key per agent lets you revoke a single agent's access without touching the others.
- **Repo access (scoped)**: only on a dashboard run with `--scoped-access`. Each key reaches only the repos granted to it, and a key with no grant reaches nothing. **Grant** picks a key, a repo and **write** (push and fetch) or **read** (fetch); **Revoke** removes a grant.
- Without `--allow-edits` the page is read-only: the list and the warnings, no forms or buttons.

## Post-quantum

- **Key exchange** (the line at the top of the page): every push session is encrypted with keys agreed at connect time. When sshd allows only post-quantum exchanges (ML-KEM or sntrup761), a session recorded today cannot be decrypted later by a quantum computer. If the page warns that classic exchanges are still accepted, apply its fix; clients then need OpenSSH 9.0 or newer.
- **Keys**: OpenSSH has no post-quantum key type yet, so ed25519 is the recommendation and the page does not warn about it. A key only proves who is logging in at that moment, so it needs replacing when quantum attacks are practical, not before. The page warns only about keys weak today: DSA and RSA under 3072 bits.

## Don't have an SSH key yet?

One command, press Enter at each prompt to accept defaults; pick a passphrase or leave blank:

```
ssh-keygen -t ed25519 -C "you@example.com"
cat ~/.ssh/id_ed25519.pub
```

Paste the `cat` output into the form above. The private half (`~/.ssh/id_ed25519`, no `.pub`) stays on your machine; never paste it anywhere.

## Common gotchas

- The PRIVATE key never goes here. Only the `.pub` half.
- ed25519 is recommended; RSA ≥ 3072 also fine. ECDSA accepted but not recommended. DSA and shorter RSA keys are marked with a warning.
- Set the remote URL on the agent side. Docker image: `ssh://git@<host>:2222/~/<repo>.git` (keep the `~/`). Bare-metal install: `ssh://git@<host>/srv/gateway/repos/<repo>.git` (port 22, full path). Health -> Diagnostics prints the exact URL for each repo.

For depth: [Quick start](https://nimblegate.com/docs/quick-start).
