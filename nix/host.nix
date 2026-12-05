{
  config,
  lib,
  pkgs,
  clubConfig,
  stalwartCliPkg,
  ...
}:

let
  cfg = config.services.brygge;
  mailBounce = import ./mail-bounce.nix {
    domain = cfg.domain;
    inherit (clubConfig) boardMailboxes;
  };
  inherit (mailBounce) bounceAddress;
  caddyLog = import ./caddy-log.nix { };
  # dmarc-reports@ in the admin inbox (BRY-713, ADR MAIL-7). Every club
  # has this mailbox (stalwart-mailbox-config makes it, ADR MAIL-6), so
  # the entry is added here and not in tfvars. It goes only into
  # /etc/brygge/board-mailboxes.json, for the API: the reconciler grants
  # admin-role users mayReadItems + maySetSeen (read_only) on it, and the inbox
  # handler refuses send, archive and upload. The board-mailbox loop in
  # stalwart-mailbox-config skips it, because the unit makes this
  # principal itself.
  dmarcReportsMailbox = {
    address = "dmarc-reports@${clubConfig.domain}";
    role = "admin";
    display_name = "DMARC reports";
    type = "shared";
    send_as = false;
    bcc_members = false;
    managed = true;
    read_only = true;
  };
  # DKIM signatures (BRY-696, ADR MAIL-5). Each id is also its DNS
  # selector. RSA `mail` always signs; ed25519 `mail-ed25519` is always
  # created but signs only once dkimEd25519Sign is set, after its public
  # key is in DNS. RSA stays first: Gmail, Microsoft 365 and Yahoo verify
  # only RSA.
  dkimRsaId = "mail";
  dkimEd25519Id = "mail-ed25519";
  dkimSignIds = [ dkimRsaId ] ++ lib.optional clubConfig.dkimEd25519Sign dkimEd25519Id;
  # Stalwart expression for an array of signature ids: ['mail', 'mail-ed25519']
  dkimSignExpr = "[" + lib.concatMapStringsSep ", " (id: "'${id}'") dkimSignIds + "]";
  caddyHosts = [
    cfg.domain
    "status.${cfg.domain}"
    "mail.${cfg.domain}"
    "webmail.${cfg.domain}"
  ];
in
{
  imports = [
    ./disko.nix
    # A separate module because `services.caddy` is defined as one attrset
    # below. Every vhost's access log goes through the redacting format
    # (BRY-657); a vhost added there must be listed in caddyHosts, and the
    # assertion below fails the build if one is missed.
    {
      services.caddy.virtualHosts = lib.genAttrs caddyHosts (host: {
        logFormat = caddyLog.logFormat host;
      });
    }
  ];

  # Fails evaluation (and so the deploy) on a board_mailboxes spec that
  # flags more than one bounce mailbox, or flags a list.
  assertions = mailBounce.assertions ++ [
    {
      # The unit makes dmarc-reports@ as an individual mailbox and the
      # entry above shares it; a tfvars entry for it would make a second
      # owner of the address (BRY-713).
      assertion = lib.all (e: lib.toLower (e.address or "") != lib.toLower dmarcReportsMailbox.address) clubConfig.boardMailboxes;
      message = "board_mailboxes must not declare ${dmarcReportsMailbox.address}: nix/host.nix adds it to the inbox spec itself (BRY-713, ADR MAIL-7).";
    }
    {
      assertion =
        config.services.caddy.logFormat == caddyLog.defaultLogFormat
        && lib.all (host: config.services.caddy.virtualHosts.${host}.logFormat == caddyLog.logFormat host)
          (lib.attrNames config.services.caddy.virtualHosts);
      message = "the Caddy global log and every virtualHost must log through nix/caddy-log.nix (BRY-657): a URL token must not reach the access log";
    }
    {
      # Signing with a key receivers can't look up makes that signature
      # fail. The tfvars key is only a proxy for "published": tf-apply it
      # before switching this on (docs/developer/mail/setup.md § 4).
      assertion = !clubConfig.dkimEd25519Sign || clubConfig.dkimEd25519PublicKey != "";
      message = "dkim_ed25519_sign is true but dkim_ed25519_public_key is empty: publish the ed25519 key with tf-apply first (BRY-696, docs/developer/mail/setup.md § 4)";
    }
    {
      # Same rule as the Terraform validation; the key is also pasted
      # into the stalwart-dkim-config script.
      assertion =
        clubConfig.dkimEd25519PublicKey == ""
        || builtins.match "[A-Za-z0-9+/]{43}=" clubConfig.dkimEd25519PublicKey != null;
      message = "dkim_ed25519_public_key must be the bare 44-character base64 key that `stalwart-cli dkim get-public-key mail-ed25519` prints, without v=DKIM1, k= or p=";
    }
    {
      # This is the production host. Demo login lets anyone sign in as a
      # seeded user. Until BRY-703 the option was emitted as
      # FEATURE_DEMOAUTH, which Go never read, so a `demoAuth = true` in
      # tfvars had no effect; now that it reaches FEATURE_DEMO_AUTH, refuse
      # it here instead of turning it on with a deploy.
      assertion = !config.services.brygge.features.demoAuth;
      message = "features.demoAuth is true in terraform/terraform.tfvars.json: demo login must stay off on the production host (BRY-703). Remove the key.";
    }
  ];

  system.stateVersion = "25.05";
  nixpkgs.hostPlatform = "x86_64-linux";

  boot = {
    loader.grub = {
      enable = true;
      efiSupport = false;
      # Cap retained boot entries so the menu (and the generations the
      # bootloader pins against nix.gc) stay bounded across deploys.
      configurationLimit = 10;
    };
    kernelParams = [ "console=ttyS0,19200n8" ];
    tmp.cleanOnBoot = true;

    # Hetzner Cloud VMs are KVM/QEMU guests with virtio devices.
    # Without these the initrd cannot find /dev/sda and the kernel
    # hangs silently after the GRUB "booting the kernel" message.
    initrd.availableKernelModules = [
      "ahci"
      "xhci_pci"
      "virtio_pci"
      "virtio_scsi"
      "virtio_blk"
      "virtio_net"
      "sd_mod"
      "sr_mod"
    ];
    initrd.kernelModules = [
      "virtio_balloon"
      "virtio_console"
      "virtio_rng"
    ];
  };

  services.qemuGuest.enable = true;

  networking = {
    hostName = clubConfig.hostname;
    useDHCP = lib.mkDefault true;
    firewall = {
      enable = true;
      allowedTCPPorts = [
        22
        80
        443
        # Mail server (simple-nixos-mailserver)
        25   # SMTP (inbound from other MTAs)
        465  # SMTPS
        587  # Submission (STARTTLS)
        993  # IMAPS
      ];
      allowedUDPPorts = [
        443
      ];
    };
  };

  time.timeZone = clubConfig.timezone;

  users.users.root.openssh.authorizedKeys.keys = clubConfig.adminSshKeys;

  services.openssh = {
    enable = true;
    # ed25519 only: no RSA host key (BRY-693). Every client known_hosts
    # entry for the host already has the ed25519 key.
    hostKeys = [
      {
        type = "ed25519";
        path = "/etc/ssh/ssh_host_ed25519_key";
      }
    ];
    settings = {
      PermitRootLogin = "prohibit-password";
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
      # Post-quantum hybrid key exchange only (BRY-693): a client without
      # one of these (OpenSSH older than 9.9 for the mlkem name) cannot
      # connect. If access breaks, boot the previous generation:
      # docs/developer/rescue-recover-ssh-access.md.
      KexAlgorithms = [
        "mlkem768x25519-sha256"
        "sntrup761x25519-sha512"
        "sntrup761x25519-sha512@openssh.com"
      ];
    };
  };

  # Internet scanners are most of sshd's journal volume. Every entry is a
  # deny (`~`) pattern on MESSAGE for a pre-authentication or scanner-only
  # line; `Accepted …`, `session opened`, `Failed …` and other `error:` /
  # `fatal:` lines are not matched and stay. Dropped lines are gone for good,
  # so debug with `sshd -D -e` (alerts-runbook.md, JournalRetentionShort).
  systemd.services.sshd.serviceConfig.LogFilterPatterns = [
    "~^Invalid user"
    "~^(Received disconnect from|Disconnected from (invalid|authenticating) user|Connection (closed|reset) by) .*\\[preauth\\]$"
    "~^banner exchange: Connection from"
    "~^error: kex_exchange_identification:"
    "~^(fatal: )?Timeout before authentication for"
    # Scanners without post-quantum key exchange fail here since BRY-693.
    "~^Unable to negotiate with .* \\[preauth\\]$"
  ];

  security.sudo.wheelNeedsPassword = false;

  nix.settings = {
    experimental-features = [
      "nix-command"
      "flakes"
    ];
    trusted-users = [
      "root"
      "@wheel"
    ];
    auto-optimise-store = true;
  };

  nix.gc = {
    automatic = true;
    dates = "weekly";
    options = "--delete-older-than 14d";
  };

  environment.systemPackages = with pkgs; [
    git
    htop
    tmux
    vim
    curl
    jq
    # dig and openssl s_client, used by the alerts runbook's checks.
    dnsutils
    openssl
    postgresql_16
    redis
    go-migrate
    # Only `stalwart-cli` from the pinned 0.15 package: it also ships a
    # `bin/stalwart` server binary that would collide with the running
    # service's on PATH.
    (runCommand "stalwart-cli" { } ''
      mkdir -p $out/bin
      ln -s ${stalwartCliPkg}/bin/stalwart-cli $out/bin/stalwart-cli
    '')
  ];

  services.postgresql = {
    enable = true;
    package = pkgs.postgresql_16;

    ensureDatabases = [
      "brygge"
    ];

    ensureUsers = [
      {
        name = "brygge";
        ensureDBOwnership = true;
      }
    ];

    authentication = lib.mkForce ''
      local all all              peer map=system-to-pg
      host  all all 127.0.0.1/32 scram-sha-256
      host  all all ::1/128      scram-sha-256
    '';

    identMap = ''
      system-to-pg root     postgres
      system-to-pg postgres postgres
      system-to-pg brygge   brygge
      # The API (OS user brygge) opens a second pool as the restricted
      # read-only role for /admin/dev/query (DEV_QUERY_DATABASE_URL).
      system-to-pg brygge   brygge_dev_ro
    '';

    settings = {
      max_connections = 100;
      shared_buffers = "256MB";
      effective_cache_size = "1GB";
    };
  };

  services.redis.servers.brygge = {
    enable = true;
    user = "brygge";
    unixSocket = "/run/redis-brygge/redis.sock";
    unixSocketPerm = 660;
    port = 0;
    # Disable RDB snapshots. This instance is a pure cache (rate-limiting, with
    # allkeys-lru eviction) — nothing needs persisting — and persisting was a
    # rollback landmine: a newer redis writes an RDB format the previous
    # generation's older redis can't read, so a rolled-back deploy left redis
    # unable to start (the 2026-09 outage). No dump file ⇒ safe rollbacks.
    save = [ ];
    settings = {
      maxmemory = "256mb";
      maxmemory-policy = "allkeys-lru";
    };
  };

  services.brygge = {
    enable = true;
    package = pkgs.brygge;
    domain = clubConfig.domain;
    environmentFile = "/etc/brygge/env";
    # Per-club feature flags from tfvars. Defaults live in nix/module.nix's
    # submodule (everything on except accounting + demoAuth); tfvars
    # carries only the keys this deployment overrides. demoAuth = true is
    # refused by the assertion above.
    features = clubConfig.features;
  };

  users.users.brygge.extraGroups = [ config.services.redis.servers.brygge.user ];

  services.uptime-kuma = {
    enable = true;
    settings = {
      HOST = "127.0.0.1";
      PORT = "3001";
    };
  };

  services.caddy = {
    enable = true;
    email = clubConfig.adminEmail;
    # The global log carries error entries (request URI included) to journald,
    # which is shipped off-host: redact it like the access logs (BRY-657).
    logFormat = caddyLog.defaultLogFormat;

    virtualHosts."${cfg.domain}".extraConfig = ''
      encode gzip zstd
      reverse_proxy 127.0.0.1:${toString cfg.port}
    '';

    virtualHosts."status.${cfg.domain}".extraConfig = ''
      reverse_proxy 127.0.0.1:3001
    '';

    # mail.<domain> serves Stalwart's HTTP listener (JMAP, admin, .well-known
    # autoconfig) behind TLS. security.acme (below) issues the cert via
    # HTTP-01 on webroot; Caddy serves the challenge alongside the proxy.
    # CORS: Bulwark (webmail.<domain>) calls JMAP cross-origin, so we need
    # to allow its origin and answer the OPTIONS preflight here.
    virtualHosts."mail.${cfg.domain}".extraConfig = ''
      tls /var/lib/acme/mail.${cfg.domain}/fullchain.pem /var/lib/acme/mail.${cfg.domain}/key.pem
      handle /.well-known/acme-challenge/* {
        root * /var/lib/acme/acme-challenge
        file_server
      }

      @preflight method OPTIONS
      handle @preflight {
        header Access-Control-Allow-Origin "https://webmail.${cfg.domain}"
        header Access-Control-Allow-Methods "GET, POST, PATCH, PUT, DELETE, OPTIONS"
        header Access-Control-Allow-Headers "Authorization, Content-Type, X-Requested-With, Origin, Accept"
        header Access-Control-Allow-Credentials "true"
        header Access-Control-Max-Age "86400"
        respond 204
      }

      header Access-Control-Allow-Origin "https://webmail.${cfg.domain}"
      header Access-Control-Allow-Credentials "true"
      header Vary "Origin"

      reverse_proxy 127.0.0.1:8088
    '';

    # Bulwark webmail (JMAP client, Next.js in a container).
    virtualHosts."webmail.${cfg.domain}".extraConfig = ''
      encode gzip zstd
      reverse_proxy 127.0.0.1:3000
    '';
  };

  # ACME cert for mail.<domain> — HTTP-01 challenge via webroot served by
  # Caddy (above). Caddy (`tls` file paths) and Stalwart (`%{file:…}%`)
  # both read it into memory, so every consumer must be told after a
  # renewal or it keeps serving the old certificate until it restarts.
  security.acme = {
    acceptTerms = true;
    defaults.email = clubConfig.adminEmail;
    certs."mail.${cfg.domain}" = {
      webroot = "/var/lib/acme/acme-challenge";
      group = "acme";
      # Run only after a renewal actually installed a new cert. Caddy's
      # NixOS ExecReload is `caddy reload --force`, which re-reads the `tls`
      # files (a plain reload skips an unchanged config). Stalwart has no
      # reload, so try-reload-or-restart restarts it: a few seconds of
      # SMTP/IMAP downtime, roughly every 60 days.
      reloadServices = [ "caddy.service" "stalwart.service" ];
    };
  };

  # Caddy needs read access to the ACME webroot (0750 acme:acme) to serve
  # the challenge tokens. Without this the cert order gets 403.
  users.users.caddy.extraGroups = [ "acme" ];

  # Stalwart Mail Server — all-in-one SMTP + IMAP + JMAP (Rust).
  # Replaces simple-nixos-mailserver. JMAP is what Bulwark speaks.
  services.stalwart = {
    enable = true;
    stateVersion = "26.05";
    openFirewall = false; # firewall ports managed above in networking.firewall

    # Bootstrap admin — read from a root-owned file outside /nix/store so
    # the password doesn't end up in the world-readable store. systemd
    # LoadCredential exposes it at /run/credentials/stalwart.service/.
    # Create the file on the server with: install -m 0400 -o root /dev/stdin /etc/stalwart/admin-password <<<"yourpassword"
    credentials.admin_password = "/etc/stalwart/admin-password";

    settings = {
      server.hostname = "mail.${cfg.domain}";

      server.tls = {
        certificate = "default";
        enable = true;
        implicit = false;
      };
      certificate."default" = {
        # security.acme (below) writes here via HTTP-01 on webroot.
        cert = "%{file:/var/lib/acme/mail.${cfg.domain}/fullchain.pem}%";
        private-key = "%{file:/var/lib/acme/mail.${cfg.domain}/key.pem}%";
        default = true;
      };

      server.listener = {
        smtp = {
          bind = [ "[::]:25" ];
          protocol = "smtp";
        };
        submissions = {
          bind = [ "[::]:465" ];
          protocol = "smtp";
          tls.implicit = true;
        };
        submission = {
          bind = [ "[::]:587" ];
          protocol = "smtp";
        };
        imaptls = {
          bind = [ "[::]:993" ];
          protocol = "imap";
          tls.implicit = true;
        };
        # HTTP (JMAP + admin + autoconfig). Caddy terminates TLS externally.
        # Port 8088 to avoid collision with brygge's API on 127.0.0.1:8080.
        http = {
          bind = [ "127.0.0.1:8088" ];
          protocol = "http";
          tls.implicit = false;
          url = "https://mail.${cfg.domain}";
        };
      };

      # All-local storage on rocksdb.
      storage = {
        data = "rocksdb";
        fts = "rocksdb";
        blob = "rocksdb";
        lookup = "rocksdb";
        directory = "internal";
      };
      store.rocksdb = {
        type = "rocksdb";
        path = "/var/lib/stalwart/data";
        compression = "lz4";
      };
      directory.internal = {
        type = "internal";
        store = "rocksdb";
      };

      session.auth = {
        mechanisms = "[plain login]";
        directory = "'internal'";
        # Every login must send as one of its own addresses, except the
        # app's `relay` login once its envelope sender has been rewritten
        # to the bounce mailbox (below). Matching on the rewritten sender
        # too means the exception closes again if the rewrite goes away.
        must-match-sender = [
          { "if" = "authenticated_as == 'relay' && sender == '${bounceAddress}'"; "then" = false; }
          { "else" = true; }
        ];
      };
      # The app sends with relay@ as header From, but relay@ is send-only
      # (quota 1): DSNs and remote bounces to it fail over quota and are
      # dropped as double bounces. Rewrite relay's envelope sender
      # (MAIL FROM / Return-Path) to the bounce mailbox so delivery
      # failures land where a person reads them. Same domain, so SPF and
      # DKIM stay aligned with the header From. `else = false` keeps
      # every other sender as-is; an empty string would blank it.
      session.mail.rewrite = [
        { "if" = "authenticated_as == 'relay'"; "then" = "'${bounceAddress}'"; }
        { "else" = false; }
      ];
      session.rcpt.directory = "'internal'";
      # Default outbound routing: local delivery for our own domain, MX
      # lookup for everything else. Do NOT set queue.strategy.route to a
      # single literal — that forces ALL mail (including outbound to
      # gmail.com etc.) to route locally, which fails with
      # "550 Mailbox not found".

      # Fallback admin — used only until a real admin account is created
      # in the admin UI. Change via the UI immediately after first login.
      authentication.fallback-admin = {
        user = "admin";
        secret = "%{file:/run/credentials/stalwart.service/admin_password}%";
      };

      # DKIM signing uses the DB-held signatures that stalwart-dkim-config
      # (below) creates: `mail` (RSA), plus `mail-ed25519` once
      # dkim_ed25519_sign is on (dkimSignExpr, top of file). Stalwart adds
      # one DKIM-Signature header per id. Left unset, 0.15 defaults to
      # `['rsa-' + sender_domain, 'ed25519-' + sender_domain]`; those ids
      # don't exist, so Stalwart logs "DKIM signer not found" and sends
      # unsigned. Keys set here shadow the same DB keys at boot and on
      # reload, so a web-admin edit of them has no effect. Never set
      # `config.local-keys` — it replaces the whole default list.
      auth.dkim.sign = [
        { "if" = "sender_domain == '${cfg.domain}'"; "then" = dkimSignExpr; }
        { "else" = "false"; }
      ];
      # ARC sealing, report/DSN signing and Sieve-generated mail default
      # to the same missing ids. ARC takes one id, so it stays RSA.
      # report.dkim and report.spf are the RFC 6591 auth-failure reports
      # (BRY-706); every report.* key Stalwart 0.15.5 reads is set here.
      auth.arc.seal = "'${dkimRsaId}'";
      report.dkim.sign = dkimSignExpr;
      report.spf.sign = dkimSignExpr;
      report.dmarc.sign = dkimSignExpr;
      report.dmarc.aggregate.sign = dkimSignExpr;
      report.tls.aggregate.sign = dkimSignExpr;
      report.dsn.sign = dkimSignExpr;
      sieve.trusted.sign = dkimSignExpr;

      # DMARC aggregate report parsing is OFF (ADR MAIL-6, BRY-690).
      # Stalwart 0.15.5 writes DEFAULT_SETTINGS into its settings store
      # on first boot, including report.analysis.addresses = "postmaster@*"
      # (crates/common/src/manager/boot.rs:92, 349-372), and merges stored
      # keys in only where no local key has the same exact name
      # (boot.rs:302-320). So omitting the key, or setting a TOML array
      # (rendered as report.analysis.addresses.0000, a different key, and
      # properties() then reads both), leaves "postmaster@*" active and
      # the inbound report parser reachable. GHSA-7hw7-gq2q-796x
      # (unauthenticated memory exhaustion in that parser, affects
      # <= 1.2.2, fixed in 1.2.3) makes that unacceptable on 0.15.5.
      # The scalar below has the stored key's exact name, so it shadows
      # the stored value, and it matches no real address. The "invalid"
      # TLD is reserved (RFC 2606) and cannot receive mail.
      # forward is set explicitly because it defaults to true
      # (crates/common/src/config/smtp/report.rs:90); with a never-matching
      # address it has no effect, and false fails closed if the address is
      # ever changed. BRY-695 tracks the upgrade to >= 1.2.3, after which
      # set the real address (ADR MAIL-6). Do not use a list here.
      #
      # Reports to dmarc-reports@ (the rua in terraform/hetzner/dns.nix)
      # land in that address's own mailbox, made by stalwart-mailbox-config.
      # It must not be a list or alias: Stalwart replaces a list address
      # with its members at RCPT time, so the report would be forwarded
      # to the list's external member (crates/smtp/src/inbound/rcpt.rs:374-388).
      report.analysis = {
        addresses = "analysis-disabled@invalid";
        forward = false;
      };
      # Metrics: Stalwart's OTLP push (metrics.open-telemetry) is not
      # enabled; nothing consumes it yet. Never enable metrics.prometheus:
      # it is served on the HTTP listener, which Caddy exposes publicly.
    };
  };

  # Stalwart needs group access to /var/lib/acme/mail.<domain>/ to read
  # the cert security.acme issues (defaults are 0750 acme:acme).
  users.users.stalwart.extraGroups = [ "acme" ];

  # Provision a dedicated `relay@<domain>` principal in Stalwart for the
  # brygge API to authenticate against when sending magic-link / invoice /
  # broadcast mail. Keeping this separate from any human mailbox (e.g.
  # info@) means brygge's credentials are unaffected by webmail-side
  # password changes or mailbox renames.
  #
  # Plaintext lives in /etc/stalwart/relay-password (root:root 0400, not
  # in /nix/store). The same plaintext goes in /etc/brygge/env as
  # SMTP_PASSWORD — the two files are the source of truth for the
  # relay credentials and must be kept in sync when rotating.
  systemd.services.stalwart-relay-account = {
    description = "Provision the brygge SMTP relay@ principal in Stalwart";
    after = [ "stalwart.service" ];
    wants = [ "stalwart.service" ];
    wantedBy = [ "multi-user.target" ];
    path = with pkgs; [ curl jq mkpasswd coreutils ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      set -eu

      ADMIN_FILE=/etc/stalwart/admin-password
      RELAY_FILE=/etc/stalwart/relay-password

      for f in "$ADMIN_FILE" "$RELAY_FILE"; do
        if [ ! -s "$f" ]; then
          echo "ERROR: required password file missing or empty: $f" >&2
          echo "  See docs/developer/mail/setup.md (step 2: admin password, step 6: relay account)." >&2
          echo "  Place a strong password with:" >&2
          echo "    install -m 0400 -o root /dev/stdin $f <<< \"<strong-password>\"" >&2
          echo "  Then: systemctl restart stalwart-relay-account" >&2
          exit 1
        fi
      done

      ADMIN=$(cat "$ADMIN_FILE")
      PLAIN=$(cat "$RELAY_FILE")
      BCRYPT=$(mkpasswd -sm bcrypt "$PLAIN")
      DOMAIN="${cfg.domain}"
      API="http://127.0.0.1:8088/api/principal"

      # Wait up to 30s for Stalwart admin API.
      for _ in $(seq 1 30); do
        if curl -fsS -o /dev/null -u "admin:$ADMIN" "$API" 2>/dev/null; then
          break
        fi
        sleep 1
      done

      # Stalwart's admin API returns 200 with {"data": null} when a
      # principal does not exist (not 404). Detect existence by reading
      # whether .data.id is present in the body.
      EXISTS=$(curl -fsS -u "admin:$ADMIN" "$API/relay" | jq -r 'if (.data.id // null) != null then "yes" else "no" end')

      if [ "$EXISTS" = "no" ]; then
        BODY=$(jq -nc \
          --arg email "relay@$DOMAIN" \
          --arg secret "$BCRYPT" \
          '{type:"individual",name:"relay",emails:[$email],secrets:[$secret],description:"Brygge SMTP send-only",roles:["user"],quota:1}')
        curl -fsS -u "admin:$ADMIN" -X POST "$API" -H 'Content-Type: application/json' -d "$BODY"
      else
        BODY=$(jq -nc --arg secret "$BCRYPT" \
          '[{action:"set",field:"secrets",value:[$secret]}]')
        curl -fsS -u "admin:$ADMIN" -X PATCH "$API/relay" -H 'Content-Type: application/json' -d "$BODY"
      fi
    '';
  };

  # Provision fixed-selector DKIM signatures in Stalwart so outbound
  # mail signs with keys whose public parts terraform/hetzner/dns.nix
  # publishes: RSA-2048 `mail` at `mail._domainkey.<domain>` and ed25519
  # `mail-ed25519` at `mail-ed25519._domainkey.<domain>` (BRY-696, ADR
  # MAIL-5). Without this, Stalwart's default behaviour can rotate keys
  # under selectors DNS doesn't know about, so receivers see
  # DKIM=permerror and DMARC passes only on the weaker SPF leg —
  # disqualifying the message from BIMI rendering on stricter providers
  # (Yahoo / Apple) and weighing into spam scores at every major receiver.
  #
  # Implementation note (Stalwart 0.15.x):
  #   The 0.15 CLI's `dkim create <rsa|ed25519> <domain> [id] [selector]`
  #   generates its own keypair and stores it inside Stalwart's DB as
  #   `signature.<id>.*`. There is no way to import an externally-managed
  #   private key via the CLI in this release. So the flow inverts
  #   compared to a typical IaC pattern: Stalwart owns the keypairs, and
  #   the operator copies the public halves out to DNS via tfvars.
  #
  # The signatures only exist in the DB; outbound mail is signed with
  # them because `auth.dkim.sign` in services.stalwart.settings (above)
  # names them. Both are always created; `mail-ed25519` signs only once
  # dkim_ed25519_sign is on, so the key can reach DNS first.
  #
  # Operator one-time setup per club instance (docs/developer/mail/setup.md § 4):
  #   1. Deploy this host config. The unit creates both signatures; the
  #      "already exists" failure on later runs is swallowed.
  #   2. Pull each public key out of Stalwart (as root on the mail host;
  #      `stalwart-cli` is on PATH via systemPackages):
  #        stalwart-cli --url http://127.0.0.1:8088 \
  #          --credentials "admin:$(cat /etc/stalwart/admin-password)" \
  #          dkim get-public-key mail      # or mail-ed25519
  #      It prints `Public DKIM key for signature <id>: "<base64>"` on
  #      stderr — the bare base64 `p=` value, no `v=DKIM1` prefix.
  #   3. RSA: the key is 2048-bit (hard-coded in 0.15), too long for one
  #      255-byte TXT string, so wrap it as `v=DKIM1; k=rsa; p=<base64>`
  #      split into two quoted strings in tfvars `dkim_public_value`.
  #      ed25519: put the bare 44-character base64 in tfvars
  #      `dkim_ed25519_public_key`; dns.nix adds `v=DKIM1; k=ed25519; p=`.
  #   4. `nix run .#tf-apply` to publish the records.
  #   5. Once `dig` shows the ed25519 record, set tfvars
  #      `dkim_ed25519_sign = true` and deploy again.
  #
  # See docs/developer/mail/setup.md and docs/developer/mail/bimi.md for
  # the operator walkthrough and verification flow.
  systemd.services.stalwart-dkim-config = {
    description = "Provision fixed-selector DKIM signatures in Stalwart";
    after = [ "stalwart.service" "stalwart-relay-account.service" ];
    wants = [ "stalwart.service" ];
    wantedBy = [ "multi-user.target" ];
    # stalwartCliPkg is the pinned 0.15.x stalwart package (provides the
    # `stalwart-cli` binary matching the 0.15.5 server); newer nixpkgs split the
    # CLI out and jumped it to an incompatible 1.x. See flake.nix / BRY-278.
    path = [ stalwartCliPkg pkgs.curl pkgs.jq pkgs.coreutils pkgs.gnugrep ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      set -eu

      ADMIN_FILE=/etc/stalwart/admin-password
      if [ ! -s "$ADMIN_FILE" ]; then
        echo "WARN: required file missing or empty: $ADMIN_FILE" >&2
        echo "  Skipping DKIM convergence — admin bootstrap not complete." >&2
        echo "  Set the admin password (see docs/developer/mail/setup.md) and run:" >&2
        echo "    systemctl restart stalwart-dkim-config" >&2
        exit 0
      fi

      ADMIN_PW=$(cat "$ADMIN_FILE")
      DOMAIN="${cfg.domain}"

      # The 0.15 CLI wants the bare base URL (no /api suffix). The raw
      # admin REST API used by the readiness probe still lives under
      # /api/principal — so we keep two forms.
      BASE_URL="http://127.0.0.1:8088"
      ADMIN_URL="$BASE_URL/api"

      # Wait up to 30 s for Stalwart's admin API to come up. Same
      # pattern as stalwart-relay-account above.
      for _ in $(seq 1 30); do
        if curl -fsS -o /dev/null -u "admin:$ADMIN_PW" "$ADMIN_URL/principal" 2>/dev/null; then
          break
        fi
        sleep 1
      done

      # Idempotent create of one signature whose id is also its selector.
      # The CLI exits non-zero when a signature with the given id already
      # exists; we swallow that so the unit converges across reboots.
      # Capture output to a variable instead of piping to tee — `cmd |
      # tee` masks cmd's exit code with tee's, hiding real CLI failures
      # behind a green "Finished".
      #
      # NOTE: the CLI's "already exists" error payload contains the
      # existing signature including the private-key PEM. We must NOT
      # log $OUT unconditionally — that would leak the private key
      # into journald. Only log a sanitised summary or the first
      # short line in the error path.
      CREATED=0
      ensure_signature() {
        ALGO=$1
        ID=$2
        OUT=$(stalwart-cli \
                --url "$BASE_URL" \
                --credentials "admin:$ADMIN_PW" \
                dkim create "$ALGO" "$DOMAIN" "$ID" "$ID" 2>&1) && RC=0 || RC=$?
        if [ "$RC" -eq 0 ]; then
          echo "DKIM signature $ID ($ALGO) created."
          CREATED=1
        elif printf '%s' "$OUT" | grep -qiE 'already exists|duplicate'; then
          echo "DKIM signature $ID ($ALGO) already present — nothing to do."
        else
          echo "ERROR: stalwart-cli dkim create $ALGO ($ID) failed (exit $RC)." >&2
          # First line only — enough to diagnose without spilling a PEM.
          printf '%s' "$OUT" | head -n 1 >&2
          exit 1
        fi
      }
      ensure_signature rsa ${dkimRsaId}
      ensure_signature ed25519 ${dkimEd25519Id}

      if [ "$CREATED" -eq 1 ]; then
        # Signatures are parsed only at boot or reload, so without this a
        # fresh host would send unsigned until the next restart.
        if curl -fsS -o /dev/null -u "admin:$ADMIN_PW" "$ADMIN_URL/reload"; then
          echo "Stalwart config reloaded; the new signatures are active."
        else
          echo "WARN: Stalwart reload failed; the signatures take effect on the next restart." >&2
        fi
      fi

      # The ed25519 key in tfvars must be the one Stalwart signs with,
      # or every ed25519 signature fails once dkim_ed25519_sign is on.
      # GET /api/dkim/<id> returns {"data": "<base64>"}, the public key
      # only.
      EXPECTED="${clubConfig.dkimEd25519PublicKey}"
      if [ -n "$EXPECTED" ]; then
        ACTUAL=$(curl -fsS -u "admin:$ADMIN_PW" "$ADMIN_URL/dkim/${dkimEd25519Id}" \
                   | jq -r '.data // empty') || ACTUAL=""
        if [ "$ACTUAL" = "$EXPECTED" ]; then
          echo "ed25519 public key matches tfvars dkim_ed25519_public_key."
        else
          echo "WARN: Stalwart's ${dkimEd25519Id} public key differs from tfvars dkim_ed25519_public_key ('$ACTUAL')." >&2
          echo "  Put Stalwart's key in tfvars, tf-apply, then deploy (docs/developer/mail/setup.md § 4)." >&2
        fi
      fi
    '';
  };

  # Bulwark webmail (JMAP client for Stalwart). Runs in a container.
  virtualisation.oci-containers = {
    backend = "podman";
    containers.bulwark = {
      image = "ghcr.io/bulwarkmail/webmail:latest";
      ports = [ "127.0.0.1:3000:3000" ];
      environment = {
        JMAP_SERVER_URL = "https://mail.${cfg.domain}";
      };
      autoStart = true;
    };
  };

  virtualisation.podman = {
    enable = true;
    dockerCompat = false;
    defaultNetwork.settings.dns_enabled = true;
  };

  system.autoUpgrade = {
    enable = false;
  };

  services.journald.settings.Journal = {
    # The JournalRetentionShort alert (docs/developer/otel/alerts) gates on
    # 85% of this cap; change both together. The cap stays fixed and the
    # steady scanner volume is filtered at the source instead
    # (LogFilterPatterns on sshd).
    SystemMaxUse = "500M";
    MaxRetentionSec = "1month";
  };

  # nixpkgs (26.11) flips the default D-Bus implementation to dbus-broker, which
  # NixOS refuses to apply on a live `switch` (it's a critical component and
  # wants a reboot), blocking deploy-rs activation. Pin classic dbus so deploys
  # switch without downtime. Moving to dbus-broker is a deliberate, reboot-gated
  # change tracked separately (BRY-279).
  services.dbus.implementation = "dbus";

  # Local recursive resolver and the system's only nameserver. Stalwart's
  # Spamhaus ZEN lookups must come from our own IP: Spamhaus refuses DNSBL
  # queries relayed through public or shared provider resolvers.
  #
  # Because this resolver recurses from the root, it cannot see tailnet
  # names. The tailnet zone is forwarded to the tailnet client's MagicDNS
  # stub (100.100.100.100) so the collector's upstream endpoint resolves;
  # every other name still recurses. MagicDNS answers are unsigned, so the
  # zone is exempt from DNSSEC validation. infra-keep-probing stops unbound
  # from parking 100.100.100.100 as down for ~15 min after the queries it
  # sees at boot, before tailscaled is up, time out.
  services.unbound = {
    enable = true;
    settings = {
      server = {
        interface = [ "127.0.0.1" "::1" ];
        access-control = [ "127.0.0.0/8 allow" "::1/128 allow" ];
        infra-keep-probing = true;
      } // lib.optionalAttrs (clubConfig.tailnetDomain != null) {
        domain-insecure = [ clubConfig.tailnetDomain ];
      };
    } // lib.optionalAttrs (clubConfig.tailnetDomain != null) {
      forward-zone = [
        {
          name = clubConfig.tailnetDomain;
          forward-addr = [ "100.100.100.100" ];
        }
      ];
    };
  };

  # Tailnet node (Headscale control server) used only as the network path for
  # telemetry export to the upstream collector.
  #
  # accept-dns=false: the tailnet client could only append 100.100.100.100
  # after the local resolver, and glibc never reaches it once unbound answers
  # NXDOMAIN, so tailnet names resolve through unbound's forward-zone instead.
  # There is no tailnet `search` domain either, so OTLP_ENDPOINT must be a
  # fully qualified name.
  # accept-routes: the upstream collector may sit on a subnet another node
  # advertises.
  #
  # extraSetFlags is applied by tailscaled-set, without re-authenticating, at
  # boot and whenever extraSetFlags changes; prefs persist in tailscaled
  # state. Login flags are `tailscale up`-only and are run by the operator,
  # repeating every non-default pref because `up` rejects omitted ones:
  # `tailscale up --login-server=<headscale-url>
  # --advertise-tags=tag:downstream --accept-dns=false --accept-routes=true`,
  # then `systemctl restart tailscaled-set`. The tag:downstream ACL lets tailnet
  # hosts dial in and allows exactly one outbound flow from this node, to the
  # upstream collector's OTLP port (<collector-ip>:4317), so a compromised
  # public VM can't pivot inward.
  services.tailscale = {
    enable = true;
    openFirewall = true;
    extraSetFlags = [
      "--accept-dns=false"
      "--accept-routes=true"
    ];
  };

  # OpenTelemetry collector. Three responsibilities:
  #   1. Scrape VM system metrics (CPU, memory, disk, network, processes),
  #      certificate expiry and journal file sizes
  #   2. Count alert-relevant Stalwart journal events into metrics
  #   3. Receive OTLP from brygge on 127.0.0.1:4317 and forward everything
  #      to the home cluster's OTel stack (endpoint set via /etc/otel/env)
  services.opentelemetry-collector = {
    enable = true;
    package = pkgs.opentelemetry-collector-contrib;
    settings = {
      receivers = {
        hostmetrics = {
          collection_interval = "30s";
          scrapers = {
            cpu = { };
            memory = { };
            disk = { };
            filesystem = {
              # Pseudo and image filesystems are never "the disk filling up".
              exclude_fs_types = {
                fs_types = [ "tmpfs" "devtmpfs" "overlay" "squashfs" "ramfs" ];
                match_type = "strict";
              };
              metrics."system.filesystem.utilization".enabled = true;
            };
            load = { };
            network = { };
            paging = { };
            processes = { };
          };
        };
        # Certificates as clients see them: the site through Caddy, and the
        # mail host through Caddy (443) and Stalwart (465). Caddy and
        # Stalwart load the certificate independently, so a renewal one of
        # them hasn't picked up shows here. Stalwart's listeners share one
        # certificate, so 465 stands in for 993 too; each probe handshake
        # also logs a line in Stalwart's journal. The TlsProbeFailing alert
        # (docs/developer/otel/alerts) lists these targets; change both.
        tls_check = {
          collection_interval = "10m";
          targets = [
            { endpoint = "${clubConfig.domain}:443"; }
            { endpoint = "mail.${clubConfig.domain}:443"; }
            { endpoint = "mail.${clubConfig.domain}:465"; }
          ];
        };
        # Journal file sizes and mtimes: with SystemMaxUse capping the
        # journal, size near the cap plus a recent oldest file means
        # retention has shrunk below MaxRetentionSec.
        file_stats = {
          include = "/var/log/journal/*/*.journal";
          collection_interval = "5m";
        };
        otlp = {
          protocols = {
            grpc.endpoint = "127.0.0.1:4317";
            http.endpoint = "127.0.0.1:4318";
          };
        };
        journald = {
          units = [
            "brygge.service"
            "stalwart.service"
            "caddy.service"
            "postgresql.service"
            "podman-bulwark.service"
          ];
        };
      };
      processors = {
        batch = {
          timeout = "10s";
          send_batch_size = 1024;
        };
        resourcedetection = {
          detectors = [ "system" "env" ];
        };
        resource = {
          attributes = [
            { key = "host.name"; value = clubConfig.hostname; action = "upsert"; }
            { key = "service.namespace"; value = clubConfig.domain; action = "upsert"; }
          ];
        };
        # The upstream exporter derives the Prometheus `job` from
        # service.namespace/service.name and leaves it unset without
        # service.name, so host-level metrics need a name of their own.
        "resource/host-identity" = {
          attributes = [
            { key = "service.name"; value = "brygge-host"; action = "insert"; }
          ];
        };
        "resource/stalwart-identity" = {
          attributes = [
            { key = "service.name"; value = "stalwart"; action = "upsert"; }
          ];
        };
        # Upstream, resource attributes other than the job/instance ones
        # only reach target_info, not the series; copy the ones that tell
        # series apart onto the data points. file_stats reports size in
        # "b", which would become a `_b` suffix; "By" maps to `_bytes`.
        "transform/host-attributes" = {
          error_mode = "ignore";
          metric_statements = [
            {
              context = "datapoint";
              statements = [
                ''set(datapoint.attributes["tlscheck.target"], resource.attributes["tlscheck.target"]) where resource.attributes["tlscheck.target"] != nil''
                ''set(datapoint.attributes["file.name"], resource.attributes["file.name"]) where resource.attributes["file.name"] != nil''
              ];
            }
            {
              context = "metric";
              statements = [
                ''set(metric.unit, "By") where metric.name == "file.size"''
              ];
            }
          ];
        };
        # Stalwart journal signals. The records carry Stalwart's event
        # description as MESSAGE and its event keys as upper-cased fields
        # (CODE, HOSTNAME, DKIMFAIL, …). The MESSAGE strings are Stalwart
        # 0.15.5's, pinned: re-check them on every Stalwart upgrade
        # (docs/developer/mail/stalwart-internals.md). Only the module's
        # default `journal` tracer may write structured events to the
        # journal; a second one would double the counts.
        #
        # A record this filter fails to evaluate is kept, not dropped, and a
        # record that then makes a count condition error loses the counts
        # for its whole batch. Non-map bodies are therefore dropped first;
        # `or` short-circuits, so the field lookups never see them.
        "filter/stalwart-signals" = {
          error_mode = "ignore";
          logs.log_record = [
            ''not IsMap(body) or not (body["_SYSTEMD_UNIT"] == "stalwart.service" and (body["MESSAGE"] == "Message rejected by remote server" or body["MESSAGE"] == "DMARC report received with warnings" or body["MESSAGE"] == "DKIM signer not found" or body["MESSAGE"] == "DSN permanent failure notification" or body["MESSAGE"] == "Discarding message after double bounce"))''
          ];
        };
        # The count connector only reads attributes, not body fields.
        "transform/stalwart-signals" = {
          error_mode = "ignore";
          log_statements = [
            {
              context = "log";
              conditions = [ ''log.body["MESSAGE"] == "Message rejected by remote server"'' ];
              statements = [
                ''set(log.attributes["server.address"], log.body["HOSTNAME"]) where log.body["HOSTNAME"] != nil''
                ''set(log.attributes["smtp.code"], String(log.body["CODE"])) where log.body["CODE"] != nil''
              ];
            }
            {
              context = "log";
              conditions = [ ''log.body["MESSAGE"] == "DSN permanent failure notification"'' ];
              statements = [ ''set(log.attributes["kind"], "dsn_permfail")'' ];
            }
            {
              context = "log";
              conditions = [ ''log.body["MESSAGE"] == "Discarding message after double bounce"'' ];
              statements = [ ''set(log.attributes["kind"], "double_bounce")'' ];
            }
          ];
        };
        # count emits delta sums, which the upstream Prometheus path drops.
        # As gauges each point is "events in this batch"; alert rules use
        # sum_over_time.
        "transform/stalwart-gauges" = {
          error_mode = "ignore";
          metric_statements = [
            {
              context = "metric";
              statements = [
                ''convert_sum_to_gauge() where IsMatch(metric.name, "^stalwart\\.journal\\.")''
              ];
            }
          ];
        };
      };
      connectors = {
        # A condition that errors drops the whole batch's counts, so every
        # condition must evaluate cleanly on any Stalwart record: missing
        # body keys compare as nil, and Int() of a non-number is nil.
        "count/stalwart" = {
          logs = {
            "stalwart.journal.remote_rejections" = {
              description = "Remote SMTP rejections of outbound mail, by remote host and reply code.";
              conditions = [ ''log.body["MESSAGE"] == "Message rejected by remote server"'' ];
              # Rejections raised by a failed connection or TLS handshake
              # carry no reply code; count them rather than drop them.
              attributes = [
                { key = "server.address"; default_value = "unknown"; }
                { key = "smtp.code"; default_value = "none"; }
              ];
            };
            "stalwart.journal.dmarc_dkim_failures" = {
              description = "Analysed DMARC aggregate reports that count at least one DKIM failure.";
              conditions = [ ''log.body["MESSAGE"] == "DMARC report received with warnings" and Int(log.body["DKIMFAIL"]) > 0'' ];
            };
            "stalwart.journal.dkim_signer_missing" = {
              description = "Outbound messages whose configured DKIM signature id does not exist.";
              conditions = [ ''log.body["MESSAGE"] == "DKIM signer not found"'' ];
            };
            "stalwart.journal.bounces" = {
              description = "Permanent delivery failures (DSN sent) and double bounces discarded.";
              conditions = [
                ''log.body["MESSAGE"] == "DSN permanent failure notification"''
                ''log.body["MESSAGE"] == "Discarding message after double bounce"''
              ];
              attributes = [ { key = "kind"; } ];
            };
          };
        };
      };
      exporters = {
        # Endpoint and auth come from /etc/otel/env (root-only, not committed):
        #   OTLP_ENDPOINT=collector.<tailnet-domain>:4317
        #   OTLP_AUTH_HEADER=Bearer <token>
        # No scheme on endpoint — gRPC OTLP exporter takes host:port directly.
        # The host must be a fully qualified tailnet name under
        # clubConfig.tailnetDomain, which unbound forwards to MagicDNS.
        # tls.insecure only disables transport TLS; over the tailnet's
        # WireGuard tunnel transport TLS is redundant. The bearer token still
        # rides in gRPC metadata headers regardless of tls.insecure.
        #
        # Retry and queue are bounded and in memory: an upstream outage
        # longer than max_elapsed_time, or one that fills the queue, drops
        # data rather than growing without limit. queue_size is the default,
        # set explicitly so the bound is visible here.
        "otlp/upstream" = {
          # Build-time default: the newer otelcol validates this config when it
          # is built, but OTLP_ENDPOINT only exists at runtime (/etc/otel/env),
          # so an unset var would validate as empty and fail the build. The
          # `:-` default keeps validate happy; at runtime the real env value
          # overrides it. `.invalid` never resolves, so a misconfigured host
          # fails to connect (logged) rather than looping into the local otlp
          # receiver on localhost.
          endpoint = "\${env:OTLP_ENDPOINT:-otel.invalid:4317}";
          tls.insecure = true;
          headers = {
            Authorization = "\${env:OTLP_AUTH_HEADER}";
          };
          retry_on_failure = {
            enabled = true;
            initial_interval = "5s";
            max_interval = "60s";
            max_elapsed_time = "10m";
          };
          sending_queue = {
            enabled = true;
            num_consumers = 2;
            queue_size = 1000;
          };
        };
      };
      service = {
        pipelines = {
          metrics = {
            receivers = [ "otlp" ];
            processors = [ "resourcedetection" "resource" "batch" ];
            exporters = [ "otlp/upstream" ];
          };
          "metrics/host" = {
            receivers = [ "hostmetrics" "tls_check" "file_stats" ];
            processors = [
              "resourcedetection"
              "resource"
              "resource/host-identity"
              "transform/host-attributes"
              "batch"
            ];
            exporters = [ "otlp/upstream" ];
          };
          # journald fans out to both `logs` (shipped as-is) and this
          # pipeline, which keeps only the counted Stalwart events.
          "logs/stalwart-signals" = {
            receivers = [ "journald" ];
            processors = [ "filter/stalwart-signals" "transform/stalwart-signals" ];
            exporters = [ "count/stalwart" ];
          };
          "metrics/stalwart-signals" = {
            receivers = [ "count/stalwart" ];
            processors = [
              "resourcedetection"
              "resource"
              "resource/stalwart-identity"
              "transform/stalwart-gauges"
              "batch"
            ];
            exporters = [ "otlp/upstream" ];
          };
          traces = {
            receivers = [ "otlp" ];
            processors = [ "resourcedetection" "resource" "batch" ];
            exporters = [ "otlp/upstream" ];
          };
          logs = {
            receivers = [ "otlp" "journald" ];
            processors = [ "resourcedetection" "resource" "batch" ];
            exporters = [ "otlp/upstream" ];
          };
        };
        telemetry = {
          # The collector's own logs go to journald. Without
          # disable_stacktrace every export error carries a ~20-frame stack
          # trace, one journal entry per frame, which during an upstream
          # outage crowds every other unit out of the journal's size cap.
          logs = {
            level = "warn";
            disable_stacktrace = true;
            sampling = {
              enabled = true;
              tick = "60s";
              initial = 5;
              thereafter = 500;
            };
          };
          # Exporter health (otelcol_exporter_sent_* / send_failed_*) on a
          # loopback Prometheus endpoint for on-host checks. It is pulled,
          # not fed into a pipeline, so it can't loop back into the exporter.
          metrics = {
            level = "basic";
            readers = [
              {
                pull.exporter.prometheus = {
                  host = "127.0.0.1";
                  port = 8888;
                };
              }
            ];
          };
        };
      };
    };
  };

  systemd.services.opentelemetry-collector = {
    # The upstream endpoint is a tailnet name: wait for the tailnet client
    # and the local resolver so the first export doesn't fail on DNS.
    after = [ "tailscaled.service" "nss-lookup.target" ];
    serviceConfig = {
      # /etc/otel/env contains OTLP_ENDPOINT and OTLP_AUTH_HEADER — managed
      # by the deployer, not Nix.
      EnvironmentFile = "/etc/otel/env";
      # Backstop for the collector's own log volume, independent of its
      # telemetry.logs settings.
      LogRateLimitIntervalSec = "60s";
      LogRateLimitBurst = 600;
    };
  };

  # Brygge sends OTLP to the local collector. Per-club tagging
  # (club.slug, club.domain) is set by brygge itself from /etc/brygge/env;
  # see telemetry.Options. Sampler arg overrides the in-code default (0.1) —
  # bump during incident debugging if needed.
  # Nightly GFS backup → Hetzner S3 (s3_bucket_backups in tfvars).
  # The bucket name comes from clubConfig (tfvars). The credentials are
  # secrets: BACKUP_S3_ACCESS_KEY and BACKUP_S3_SECRET_KEY in
  # /etc/brygge/env, never in this file (it lands in the world-readable
  # /nix/store; BRY-699).
  # Pre-deploy snapshots are kept locally on the server; the deploy script
  # also pulls the latest to ~/brygge-backups/ on the deployer's machine.
  services.brygge.backup = {
    enable = true;
    s3Endpoint = "https://nbg1.your-objectstorage.com";
    s3Bucket = clubConfig.s3BucketBackups;
    s3Prefix = "brygge/backups";
    preDeployBackup.enable = true;
  };

  # Faktura delivery log (BRY-581). The API runs without journal access;
  # each request connects to this socket and a short-lived helper, a dynamic
  # user in systemd-journal, answers with Stalwart's delivery events for the
  # one recipient it is given (nix/mail-log-helper.sh). Only the brygge group
  # can connect.
  systemd.sockets.brygge-mail-log = {
    description = "Brygge faktura delivery-log helper socket";
    wantedBy = [ "sockets.target" ];
    listenStreams = [ "/run/brygge-mail-log.sock" ];
    socketConfig = {
      Accept = true;
      SocketUser = "root";
      SocketGroup = "brygge";
      SocketMode = "0660";
      MaxConnections = 4;
    };
  };
  systemd.services."brygge-mail-log@" = {
    description = "Brygge faktura delivery-log helper";
    serviceConfig = {
      ExecStart = lib.getExe (pkgs.writeShellApplication {
        name = "brygge-mail-log";
        runtimeInputs = [ pkgs.systemd pkgs.jq ];
        text = builtins.readFile ./mail-log-helper.sh;
      });
      StandardInput = "socket";
      StandardOutput = "socket";
      StandardError = "journal";
      DynamicUser = true;
      SupplementaryGroups = [ "systemd-journal" ];
      RuntimeMaxSec = 30;
      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      PrivateTmp = true;
      PrivateDevices = true;
      PrivateNetwork = true;
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectControlGroups = true;
      RestrictAddressFamilies = [ "AF_UNIX" ];
      RestrictNamespaces = true;
      LockPersonality = true;
      MemoryDenyWriteExecute = true;
      SystemCallArchitectures = "native";
    };
  };

  services.brygge.extraEnvironment = {
    OTEL_EXPORTER_OTLP_ENDPOINT = "http://127.0.0.1:4317";
    OTEL_EXPORTER_OTLP_PROTOCOL = "grpc";
    OTEL_SERVICE_NAME = "brygge-api";
    OTEL_TRACES_SAMPLER_ARG = "0.1";
    # Mount POST /api/v1/dev/query for developer bearer tokens (BRY-115) so
    # an external tool can run read-only, PII-masked queries without SSH.
    # Tokens are minted per use under Admin → Developer tokens.
    DEV_QUERY_TOKENS_ENABLED = "true";
    # Magic-link / share URLs use this as the public origin. Without it,
    # config defaults to the dev Vite URL (http://localhost:5173).
    FRONTEND_URL = "https://${clubConfig.domain}";
    # Per-club identity — sourced from clubConfig (tfvars) instead of
    # /etc/brygge/env to eliminate the silent-fallback failure mode
    # (missing CLUB_NAME → NavBar shows "Brygge", emails say "your club").
    CLUB_SLUG = clubConfig.slug;
    CLUB_NAME = clubConfig.name;
    # S3_ACCESS_KEY and S3_SECRET_KEY are secrets: /etc/brygge/env (BRY-699).
    S3_ENDPOINT    = clubConfig.s3Endpoint;
    S3_BUCKET_DOCS  = clubConfig.s3BucketDocs;
    S3_BUCKET_LEGAL = clubConfig.s3BucketLegal;

    # Role-gated shared inbox (DIL-275/276). Backend's mail.Reconciler
    # reads the spec from this JSON file and talks to Stalwart's admin
    # API on the loopback. The admin credentials themselves (Basic-auth
    # password) live in /etc/brygge/env as STALWART_ADMIN_PASSWORD —
    # mirror of /etc/stalwart/admin-password, kept in sync by the
    # operator when rotating.
    STALWART_ADMIN_URL = "http://127.0.0.1:8088";
    BRYGGE_MAILBOXES_PATH = "/etc/brygge/board-mailboxes.json";
    # Service-password map per shared principal (DIL-276). Generated
    # by stalwart-mailbox-config.service. The brygge user must be
    # able to read this — see the systemd unit's tmpfiles rule.
    STALWART_MAILBOX_PASSWORDS_PATH = "/etc/stalwart/board-mailbox-passwords.json";
    # Faktura delivery log: the helper socket defined above.
    MAIL_LOG_SOCKET = "/run/brygge-mail-log.sock";
  } // lib.optionalAttrs clubConfig.sesEnabled {
    # Amazon SES (terraform/aws/ses.nix builds the same names from the slug).
    # The worker resolves the queue URLs itself; its AWS_ACCESS_KEY_ID /
    # AWS_SECRET_ACCESS_KEY are secrets and live in /etc/brygge/env.
    SES_REGION            = clubConfig.awsRegion;
    SES_CONFIGURATION_SET = "brygge-${clubConfig.slug}";
    SES_EVENTS_QUEUE_NAME = "brygge-${clubConfig.slug}-ses-events";
    SES_EVENTS_DLQ_NAME   = "brygge-${clubConfig.slug}-ses-events-dlq";
  } // lib.optionalAttrs (clubConfig.sesEnabled && clubConfig.sesSending) {
    # App mail through the SES SMTP interface; the SMTP_* relay in
    # /etc/brygge/env (Stalwart) stays as the magic-link fallback. Unset,
    # the API sends through Stalwart.
    EMAIL_PROVIDER = "ses";
  };

  # Pre-create the password-map file so the systemd unit can write to
  # it with predictable ownership (root:brygge 0640). brygge needs
  # group-read; nobody else needs anything. The dir line widens
  # /etc/stalwart traversal to the brygge group — required, otherwise
  # group-read on the file inside is unreachable. Stalwart's own files
  # (admin-password, relay-password, dkim/) keep their own
  # mode-0400/0700 root-only perms; the dir only grants traverse.
  systemd.tmpfiles.rules = [
    "d /etc/stalwart 0750 root brygge -"
    "f /etc/stalwart/board-mailbox-passwords.json 0640 root brygge -"
  ];

  # Source of truth for role→mailbox mapping. Pure data from tfvars,
  # plus the dmarc-reports@ entry (BRY-713); consumed by both
  # stalwart-mailbox-config.service (principal upsert, which skips the
  # dmarc-reports@ entry) and brygge backend (ACL reconciler).
  environment.etc."brygge/board-mailboxes.json" = {
    mode = "0444";
    text = builtins.toJSON (clubConfig.boardMailboxes ++ [ dmarcReportsMailbox ]);
  };

  # Hard-gate brygge.service on the inbox prerequisites. If the
  # validate unit below fails, brygge fails to start, the activation
  # script exits non-zero, and deploy-rs rolls back to the previous
  # generation. No silent half-working state.
  systemd.services.brygge = {
    after = [ "brygge-inbox-validate.service" ];
    requires = [ "brygge-inbox-validate.service" ];
  };

  # Validates that the brygge user can read the service-password map
  # produced by stalwart-mailbox-config.service AND that every
  # managed shared mailbox in the spec has a password entry. Runs as
  # the brygge user so a perms regression on /etc/stalwart/ is
  # caught here rather than surfacing as a runtime warning. Fails
  # the deploy if anything is off.
  systemd.services.brygge-inbox-validate = {
    description = "Validate brygge shared-inbox prerequisites (DIL-276)";
    after = [ "stalwart-mailbox-config.service" ];
    requires = [ "stalwart-mailbox-config.service" ];
    before = [ "brygge.service" ];
    wantedBy = [ "brygge.service" ];
    path = with pkgs; [ jq coreutils ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      User = "brygge";
      Group = "brygge";
    };
    script = ''
      set -eu
      SPEC=/etc/brygge/board-mailboxes.json
      PWFILE=/etc/stalwart/board-mailbox-passwords.json

      if [ ! -s "$SPEC" ]; then
        echo "OK: no board mailboxes declared — feature off, nothing to validate."
        exit 0
      fi

      # read_only entries (dmarc-reports@, BRY-713) are checked below
      # but only warn: the board inbox must not fail to start because
      # the DMARC report mailbox has no password yet.
      SHARED=$(jq -r \
        '[.[] | select((.type // "shared") == "shared" and (.managed // true) and ((.read_only // false) | not)) | .address] | .[]' \
        "$SPEC")
      READONLY=$(jq -r \
        '[.[] | select((.type // "shared") == "shared" and (.managed // true) and (.read_only // false)) | .address] | .[]' \
        "$SPEC")
      while IFS= read -r ADDR; do
        [ -z "$ADDR" ] && continue
        PW=$(jq -r --arg a "$ADDR" '.[$a] // ""' "$PWFILE" 2>/dev/null || true)
        if [ -z "$PW" ]; then
          echo "WARN: no service password for read-only mailbox $ADDR; it will not show in the admin inbox." >&2
          echo "  Check the stalwart-mailbox-config journal (dmarc-reports lines)." >&2
        fi
      done <<<"$READONLY"
      unset PW

      if [ -z "$SHARED" ]; then
        echo "OK: no managed shared mailboxes — nothing to validate."
        exit 0
      fi

      if [ ! -r "$PWFILE" ]; then
        echo "ERROR: $PWFILE is not readable as $(id -un)." >&2
        echo "  Check /etc/stalwart traversal perms (need 0750 root:brygge or wider)." >&2
        ls -la "$PWFILE" >&2 2>/dev/null || true
        ls -ld /etc/stalwart >&2 || true
        exit 1
      fi

      MISSING=""
      while IFS= read -r ADDR; do
        [ -z "$ADDR" ] && continue
        PW=$(jq -r --arg a "$ADDR" '.[$a] // ""' "$PWFILE")
        if [ -z "$PW" ]; then
          MISSING="''${MISSING:+$MISSING }$ADDR"
        fi
      done <<<"$SHARED"

      if [ -n "$MISSING" ]; then
        echo "ERROR: missing service passwords for: $MISSING" >&2
        echo "  Run: systemctl restart stalwart-mailbox-config" >&2
        echo "  Or check the unit's journal for the underlying failure." >&2
        exit 1
      fi

      echo "OK: validated $(echo "$SHARED" | wc -l) shared mailbox(es) have passwords readable by $(id -un)."
    '';
  };

  # Provision role-mapped board mailboxes (kasserar@, styre@, …) as
  # Stalwart principals. Reader ACLs are *not* touched here — they
  # Provision the brygge_dev_ro Postgres role used by the /admin/dev/query
  # endpoint (DIL-365). Runs as the postgres superuser via peer auth
  # because role creation / role-membership grants / ALTER DEFAULT
  # PRIVILEGES are out of reach for the brygge app user. Ordered before
  # brygge-migrate so the migration's table-level grants find the role.
  # Idempotent — re-runs on every activation are cheap no-ops.
  systemd.services.brygge-dev-query-role = {
    description = "Provision brygge_dev_ro Postgres role for /admin/dev/query (DIL-365)";
    after = [ "postgresql.service" ];
    requires = [ "postgresql.service" ];
    wantedBy = [ "brygge-migrate.service" ];
    before = [ "brygge-migrate.service" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      User = "postgres";
    };
    script = ''
      set -eu
      ${pkgs.postgresql_16}/bin/psql -d brygge <<'SQL'
        DO $$
        BEGIN
            IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'brygge_dev_ro') THEN
                CREATE ROLE brygge_dev_ro;
            END IF;
        END
        $$;

        -- LOGIN so the API can connect AS this role via a dedicated pool
        -- (peer/ident, no password) instead of SET ROLE on the brygge
        -- connection — SET ROLE is reversible and was never a real
        -- boundary (BRY-285). NOT a member of brygge: a session that is
        -- already brygge_dev_ro has no higher role to reset to.
        ALTER ROLE brygge_dev_ro LOGIN;
        REVOKE brygge_dev_ro FROM brygge;

        -- Pin the read-only / timeout / search_path GUCs on the role so
        -- they hold for every connection regardless of what the client
        -- sets. search_path puts the PII-masking views (dev_masked,
        -- BRY-287) ahead of public.
        ALTER ROLE brygge_dev_ro SET default_transaction_read_only = on;
        ALTER ROLE brygge_dev_ro SET statement_timeout = '15s';
        ALTER ROLE brygge_dev_ro SET idle_in_transaction_session_timeout = '15s';
        ALTER ROLE brygge_dev_ro SET search_path = dev_masked, public;
        -- Audit trail: every query by the role (the SSH `just prod-query`
        -- path and the HTTP endpoint) lands in the host journal.
        ALTER ROLE brygge_dev_ro SET log_statement = 'all';

        GRANT USAGE ON SCHEMA public TO brygge_dev_ro;

        -- Table-level grants are default-DENY + an explicit allowlist,
        -- owned by migration 000095 (BRY-286); the dev_masked.* view grants
        -- live in the repeatable migrations/repeatable/dev_masked.sql. This
        -- unit only provisions the role itself (runs before brygge-migrate).
SQL
    '';
  };

  # converge from Brygge's user_roles table via the backend reconciler.
  # See DIL-275/276 for the full design.
  systemd.services.stalwart-mailbox-config = {
    description = "Provision role-mapped board mailboxes in Stalwart (DIL-276)";
    after = [ "stalwart.service" "stalwart-relay-account.service" ];
    wants = [ "stalwart.service" ];
    wantedBy = [ "multi-user.target" ];
    # systemd provides systemctl for the postmaster cache-clearing restart.
    path = with pkgs; [ curl jq coreutils openssl systemd ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      set -eu

      # Stalwart caches recipient lookups (directory cache, 24h positive
      # TTL). After postmaster changes type (individual -> list) the cached
      # "mailbox" answer makes SMTP skip list expansion and local delivery
      # 550s "This account is not authorized to receive email". Only a
      # restart clears the cache. Lists themselves are never cached
      # (crates/directory/src/core/cache.rs:46-51), but an RCPT for
      # dmarc-reports@ between its removal from the list and its creation
      # is cached as invalid for 1 h (ttl_neg), so the restart is useful
      # there too. --no-block: this unit is After= and
      # Wants= stalwart (no PartOf/BindsTo/Requires), so the restart cannot
      # stop this unit, but a blocking call would wait on stalwart's start
      # while we hold the deploy. It runs at the very end so the board
      # mailbox calls below never hit a restarting API.
      RESTART_STALWART=no
      restart_stalwart_if_needed() {
        if [ "$RESTART_STALWART" = yes ]; then
          systemctl try-restart --no-block stalwart.service \
            && echo "restarted stalwart to clear its 24h recipient cache (postmaster was cached as a mailbox, or dmarc-reports@ as an unknown address)" \
            || echo "WARN: could not restart stalwart; restart it by hand to clear the recipient cache" >&2
        fi
      }

      SPEC=/etc/brygge/board-mailboxes.json
      ADMIN_FILE=/etc/stalwart/admin-password
      PWFILE=/etc/stalwart/board-mailbox-passwords.json

      if [ ! -s "$ADMIN_FILE" ]; then
        echo "WARN: $ADMIN_FILE missing — skipping mailbox provisioning." >&2
        exit 0
      fi

      ADMIN=$(cat "$ADMIN_FILE")
      API="http://127.0.0.1:8088/api/principal"
      # Ownership marker for principals this unit manages. It lives in
      # `urls`, never in `description`: Stalwart copies the description
      # into the account's default JMAP Identity, whose name is the
      # sender name every recipient sees.
      MANAGED_URN="urn:brygge:managed-by:brygge-tf"

      # Initialise the password map if missing or empty. The
      # tmpfiles rule creates the file with the right perms; we just
      # need to seed it with valid JSON.
      if [ ! -s "$PWFILE" ]; then
        echo '{}' > "$PWFILE"
        chmod 0640 "$PWFILE"
        chown root:brygge "$PWFILE"
      fi

      # Hard-fail if Stalwart isn't responsive within 60s. The
      # brygge-inbox-validate.service below also depends on this
      # unit, so a failure here propagates through to brygge.service
      # and ultimately to the deploy-rs activation step (rolling back
      # rather than soft-degrading to a half-working inbox).
      READY=no
      for _ in $(seq 1 60); do
        if curl -fsS -o /dev/null -u "admin:$ADMIN" "$API" 2>/dev/null; then
          READY=yes; break
        fi
        sleep 1
      done
      if [ "$READY" != "yes" ]; then
        echo "ERROR: stalwart admin API unreachable after 60s." >&2
        echo "  Service stalwart.service must be running and authenticated." >&2
        exit 1
      fi

      # System alias: postmaster@ → operator email (admin_email in tfvars).
      # Created on every deploy regardless of board_mailboxes config. Also
      # the bounce address for app mail when no board mailbox sets
      # receives_bounces (nix/mail-bounce.nix).
      # Label, marker and members are always synced so admin_email changes
      # propagate on redeploy.
      POSTMASTER_ADDR="postmaster@${clubConfig.domain}"
      # The DMARC report address (rua, terraform/hetzner/dns.nix). It is
      # NOT part of the postmaster list: a list address is replaced by its
      # members at RCPT time, so reports would be forwarded to ADMIN_EMAIL
      # (ADR MAIL-6, BRY-690). It is its own mailbox, made further down.
      REPORT_ADDR="${dmarcReportsMailbox.address}"
      REPORT_NAME="dmarc-reports"
      REPORT_PWFILE=/etc/stalwart/dmarc-reports-password
      ADMIN_EMAIL="${clubConfig.adminEmail}"
      # No -f and `|| true`: a missing principal answers 404 (or nothing
      # usable), which must read as "does not exist", not abort the unit.
      PM_JSON=$(curl -sS --max-time 30 -u "admin:$ADMIN" "$API/postmaster" || true)
      EXISTS=$(printf '%s' "$PM_JSON" \
                 | jq -r 'if (.data.id? // null) != null then "yes" else "no" end' 2>/dev/null || echo no)
      PM_TYPE=$(printf '%s' "$PM_JSON" | jq -r '.data.type? // ""' 2>/dev/null || true)
      PM_SKIP=no
      CONVERTED=no
      # Dry run: `touch /etc/brygge/postmaster-export-dryrun` and restart this
      # unit to export and verify without deleting anything (BRY-409).
      DRY=no
      if [ -e /etc/brygge/postmaster-export-dryrun ]; then DRY=yes; fi

      # BRY-409: Stalwart expands `externalMembers` only for type "list".
      # A postmaster that already exists as an individual mailbox (made by
      # hand or by an older deploy) is PATCHed without error but never
      # forwards, so reports and bounces pile up unread. A principal's type
      # cannot be changed, so it is deleted and recreated, but only after
      # its messages are exported to /var/lib/stalwart-exports (root-only,
      # outside /nix/store, not part of the pg_dump backup) and the export
      # is verified. Any failure leaves postmaster untouched.
      #
      # Export via JMAP as the account itself (the way the board reconciler
      # authenticates): ADD a throwaway secret (existing secrets are never
      # replaced) and remove it again on exit, list every Email id in one
      # sorted query, fetch the blobIds, download each message as a raw
      # .eml, compare the count with the server total, then re-check the
      # total immediately before the DELETE so a message that arrived during
      # the export aborts the conversion. Mail accepted in the few
      # milliseconds between that re-check and the DELETE is still lost.
      #
      # Exit status: 0 exported and deleted, 10 dry run done, anything else
      # failed (principal untouched).
      export_postmaster() (
        umask 077
        JM="http://127.0.0.1:8088"
        DEST="/var/lib/stalwart-exports/postmaster-$(date +%Y%m%d-%H%M%S)" || exit 1
        TMPPW=""
        ADDED=no
        KEEP=no
        ORIG=$(printf '%s' "$PM_JSON" | jq -c '.data.secrets // [] | sort' 2>/dev/null || echo '[]')
        cleanup() {
          RC=$?
          trap - EXIT
          if [ "$ADDED" = yes ]; then
            NOWJ=$(curl -sS --max-time 30 -u "admin:$ADMIN" "$API/postmaster" || true)
            if printf '%s' "$NOWJ" | jq -e '(.data.id? // null) != null' >/dev/null 2>&1; then
              BODY=$(jq -nc --arg pw "$TMPPW" '[{action:"removeItem",field:"secrets",value:$pw}]') || BODY=""
              if [ -z "$BODY" ] || ! curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
                   -H 'Content-Type: application/json' -d "$BODY" >/dev/null; then
                echo "WARN: could not remove the temporary postmaster secret" >&2
              fi
              # The server may store the secret hashed, so removing it by
              # value might not match; compare with the original list and
              # put that back if they differ.
              NOW=$(curl -sS --max-time 30 -u "admin:$ADMIN" "$API/postmaster" \
                      | jq -c '.data.secrets // [] | sort' 2>/dev/null || echo '[]')
              if [ "$NOW" != "$ORIG" ] && [ "$ORIG" != "[]" ]; then
                BODY=$(jq -nc --argjson s "$ORIG" '[{action:"set",field:"secrets",value:$s}]') || BODY=""
                [ -z "$BODY" ] || curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
                  -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
                  || echo "WARN: could not restore the original postmaster secrets" >&2
              fi
            fi
          fi
          if [ "$RC" -ne 0 ] && [ "$KEEP" != yes ]; then rm -rf "$DEST"; fi
          exit "$RC"
        }
        trap cleanup EXIT

        install -d -m 0700 /var/lib/stalwart-exports "$DEST" || exit 1
        TMPPW=$(openssl rand -base64 24 | tr -d '=+/' | head -c 32) || exit 1
        [ "''${#TMPPW}" -ge 24 ] || exit 1
        BODY=$(jq -nc --arg pw "$TMPPW" '[{action:"addItem",field:"secrets",value:$pw}]') || exit 1
        ADDED=yes
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
             -H 'Content-Type: application/json' -d "$BODY" >/dev/null || exit 1

        # /.well-known/jmap only redirects (307) to /jmap/session. The session
        # URLs name http://mail.<domain>:8088, so the origin is swapped for
        # the loopback address below instead of resolving that host.
        SESS=$(curl -fsS --max-time 30 -u "postmaster:$TMPPW" "$JM/jmap/session") || exit 1
        ACCT=$(printf '%s' "$SESS" | jq -er '.primaryAccounts["urn:ietf:params:jmap:mail"]') || exit 1
        APIURL=$(printf '%s' "$SESS" | jq -er --arg o "$JM" '.apiUrl | sub("^https?://[^/]+"; $o)') || exit 1
        DLTPL=$(printf '%s' "$SESS" | jq -er --arg o "$JM" '.downloadUrl | sub("^https?://[^/]+"; $o)') || exit 1
        PAGESZ=$(printf '%s' "$SESS" | jq -er \
          '(.capabilities["urn:ietf:params:jmap:core"].maxObjectsInGet // 500) | if . > 500 then 500 else . end') || exit 1

        jmap() {
          curl -fsS --max-time 30 -u "postmaster:$TMPPW" -X POST \
               -H 'Content-Type: application/json' -d "$1" "$APIURL"
        }
        query_page() {
          jmap "$(jq -nc --arg a "$ACCT" --argjson p "$1" --argjson l "$2" \
            '{using:["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],
              methodCalls:[["Email/query",{accountId:$a,sort:[{property:"receivedAt",isAscending:true}],position:$p,limit:$l,calculateTotal:true},"q"]]}')"
        }

        : > "$DEST/.ids"
        POS=0
        GOT=0
        TOTAL=0
        while :; do
          R=$(query_page "$POS" "$PAGESZ") || exit 1
          printf '%s' "$R" | jq -e '.methodResponses[0][0] == "Email/query"' >/dev/null || exit 1
          TOTAL=$(printf '%s' "$R" | jq -er '.methodResponses[0][1].total') || exit 1
          printf '%s' "$R" | jq -r '.methodResponses[0][1].ids[]' >> "$DEST/.ids" || exit 1
          GOT=$(wc -l < "$DEST/.ids")
          [ "$GOT" -lt "$TOTAL" ] || break
          [ "$GOT" -gt "$POS" ] || exit 1
          POS=$GOT
        done
        [ "$GOT" -eq "$TOTAL" ] || exit 1
        echo "postmaster has $TOTAL message(s) to export" >&2

        split -l "$PAGESZ" "$DEST/.ids" "$DEST/.chunk." || exit 1
        N=0
        for CHUNK in "$DEST"/.chunk.*; do
          [ -e "$CHUNK" ] || continue
          IDS=$(jq -R . < "$CHUNK" | jq -sc .) || exit 1
          R=$(jmap "$(jq -nc --arg a "$ACCT" --argjson ids "$IDS" \
            '{using:["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],
              methodCalls:[["Email/get",{accountId:$a,ids:$ids,properties:["blobId"]},"g"]]}')") || exit 1
          printf '%s' "$R" | jq -e --argjson ids "$IDS" \
            '.methodResponses[0][0] == "Email/get"
             and ((.methodResponses[0][1].notFound // []) | length) == 0
             and (.methodResponses[0][1].list | length) == ($ids | length)' >/dev/null || exit 1
          printf '%s' "$R" | jq -r '.methodResponses[0][1].list[].blobId' > "$DEST/.blobs" || exit 1
          while read -r BLOB; do
            N=$((N + 1))
            URL=$(printf '%s' "$DLTPL" | sed -e "s|{accountId}|$ACCT|" -e "s|{blobId}|$BLOB|" \
                    -e 's|{name}|message.eml|' -e 's|{type}|message%2Frfc822|')
            curl -fsS --max-time 30 --retry 2 -u "postmaster:$TMPPW" -o "$DEST/$N.eml" "$URL" || exit 1
            [ -s "$DEST/$N.eml" ] || exit 1
          done < "$DEST/.blobs"
          echo "exported $N/$TOTAL postmaster message(s)" >&2
        done
        rm -f "$DEST/.ids" "$DEST/.blobs" "$DEST"/.chunk.*
        COUNT=$(find "$DEST" -name '*.eml' | wc -l)
        [ "$COUNT" -eq "$TOTAL" ] || exit 1

        # Re-check right before the DELETE: mail that arrived during the
        # export is not in the archive, so do not delete.
        R=$(query_page 0 1) || exit 1
        T2=$(printf '%s' "$R" | jq -er '.methodResponses[0][1].total') || exit 1
        if [ "$T2" -ne "$TOTAL" ]; then
          echo "WARN: postmaster changed during export ($TOTAL -> $T2 messages); not converting, will retry" >&2
          exit 1
        fi
        KEEP=yes
        echo "exported $COUNT postmaster message(s), $(du -sk "$DEST" | cut -f1) KiB, to $DEST" >&2
        if [ "$DRY" = yes ]; then
          echo "dry run: would convert ($COUNT messages exported to $DEST)" >&2
          exit 10
        fi
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X DELETE "$API/postmaster" >/dev/null || exit 1
        exit 0
      )

      if [ "$EXISTS" = "yes" ] && [ "$PM_TYPE" != "list" ]; then
        echo "converting postmaster from $PM_TYPE to list" >&2
        RC=0
        export_postmaster || RC=$?
        case "$RC" in
          0)  EXISTS=no; CONVERTED=yes ;;
          10) PM_SKIP=yes ;;
          *)  echo "WARN: postmaster not converted (export, re-check or delete failed); it stays a $PM_TYPE" >&2 ;;
        esac
      fi
      if [ "$EXISTS" = "no" ]; then
        BODY=$(jq -nc \
          --arg email "$POSTMASTER_ADDR" \
          --arg m "$ADMIN_EMAIL" \
          --arg urn "$MANAGED_URN" \
          '{type:"list", name:"postmaster", emails:[$email], externalMembers:[$m], description:"System postmaster", urls:[$urn], quota:0}')
        if curl -fsS --max-time 30 -u "admin:$ADMIN" -X POST "$API" \
                -H 'Content-Type: application/json' -d "$BODY" >/dev/null; then
          echo "created postmaster list"
          # Created only when absent: right after a conversion (or a retry of
          # one whose create failed). Steady state never reaches here.
          RESTART_STALWART=yes
        elif [ "$CONVERTED" = yes ]; then
          echo "ERROR: postmaster was deleted but the list could not be created (another principal may already own $POSTMASTER_ADDR); the old mail is in /var/lib/stalwart-exports" >&2
          exit 1
        else
          echo "WARN: failed to create postmaster (another principal may already own $POSTMASTER_ADDR)" >&2
        fi
      fi
      if [ "$PM_SKIP" != yes ]; then
        # Separate PATCHes: Stalwart rejects a PATCH as a whole, so a bad
        # member must not also block the label/marker refresh.
        BODY=$(jq -nc --arg urn "$MANAGED_URN" \
          '[{action:"set",field:"description",value:"System postmaster"},
            {action:"set",field:"urls",value:[$urn]}]')
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
             -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
          || echo "WARN: failed to refresh postmaster description/urls" >&2
        # "set" replaces the list, so an alias added by hand in the web
        # admin is removed, as for externalMembers below. This also takes
        # dmarc-reports@ off a list that an older deploy gave it (BRY-690).
        BODY=$(jq -nc --arg email "$POSTMASTER_ADDR" \
          '[{action:"set",field:"emails",value:[$email]}]')
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
             -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
          && echo "synced postmaster addresses: $POSTMASTER_ADDR" \
          || echo "WARN: failed to sync postmaster addresses; $REPORT_ADDR may still be on the postmaster list and be forwarded" >&2
        # `externalMembers`, not `members`: Stalwart resolves `members` by
        # principal name, so an outside address there is not found and a
        # list with no members accepts and discards every message.
        BODY=$(jq -nc --arg m "$ADMIN_EMAIL" '[{action:"set",field:"externalMembers",value:[$m]}]')
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/postmaster" \
             -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
          && echo "synced postmaster → $ADMIN_EMAIL" \
          || echo "WARN: failed to sync postmaster members" >&2
        # Verify the end state so one journal line answers "does it forward"
        # and "does the report address exist".
        if curl -fsS --max-time 30 -u "admin:$ADMIN" "$API/postmaster" \
             | jq -e --arg m "$ADMIN_EMAIL" --arg p "$POSTMASTER_ADDR" --arg r "$REPORT_ADDR" \
                 '.data.type == "list"
                  and ((.data.externalMembers // []) | index($m) != null)
                  and ((.data.emails // []) | (.[0] == $p) and (index($r) == null))' \
             >/dev/null; then
          echo "postmaster ok: list → $ADMIN_EMAIL, address $POSTMASTER_ADDR (not $REPORT_ADDR)"
        else
          echo "WARN: postmaster not a list after sync" >&2
        fi
      fi

      # dmarc-reports@: an individual mailbox of its own (ADR MAIL-6,
      # BRY-690). Not a list, no forwarding, no externalMembers, so RCPT
      # accepts it and the report is stored, never forwarded and (with
      # report.analysis off) never parsed. Runs after the postmaster sync
      # above, which frees the address; Stalwart refuses a second owner.
      # The login secret is random, kept in $REPORT_PWFILE (root 0400,
      # outside /nix/store) and never printed; Stalwart gets only its $6$
      # hash. It is set in the create call, and once more only if the
      # file is lost. It is never added or removed temporarily on an
      # existing principal (BRY-687). roles ["user"] is required: without
      # it the principal cannot receive mail or log in.
      RP_JSON=$(curl -sS --max-time 30 -u "admin:$ADMIN" "$API/$REPORT_NAME" || true)
      RP_EXISTS=$(printf '%s' "$RP_JSON" \
                    | jq -r 'if (.data.id? // null) != null then "yes" else "no" end' 2>/dev/null || echo no)
      RP_TYPE=$(printf '%s' "$RP_JSON" | jq -r '.data.type? // ""' 2>/dev/null || true)
      # Stores a new random secret: the plaintext goes to a temp file, the
      # $6$ hash to Stalwart, and the file is installed as $REPORT_PWFILE
      # (root 0400) only when Stalwart accepted the hash. Prints nothing
      # secret. Usage: new_report_secret create|set
      new_report_secret() {
        RP_TMP=$(mktemp /etc/stalwart/.dmarc-reports-password.XXXXXX) || return 1
        RP_PW=$(openssl rand -base64 24 | tr -d '=+/' | head -c 32)
        printf '%s' "$RP_PW" > "$RP_TMP"
        RP_HASH=$(printf '%s' "$RP_PW" | openssl passwd -6 -stdin) || { rm -f "$RP_TMP"; return 1; }
        if [ "$1" = create ]; then
          BODY=$(jq -nc --arg name "$REPORT_NAME" --arg email "$REPORT_ADDR" \
                   --arg h "$RP_HASH" --arg urn "$MANAGED_URN" \
            '{type:"individual", name:$name, emails:[$email], secrets:[$h], roles:["user"], description:"DMARC reports", urls:[$urn], quota:104857600}')
          curl -fsS --max-time 30 -u "admin:$ADMIN" -X POST "$API" \
               -H 'Content-Type: application/json' -d "$BODY" >/dev/null || { rm -f "$RP_TMP"; return 1; }
        else
          BODY=$(jq -nc --arg h "$RP_HASH" '[{action:"set",field:"secrets",value:[$h]}]')
          curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/$REPORT_NAME" \
               -H 'Content-Type: application/json' -d "$BODY" >/dev/null || { rm -f "$RP_TMP"; return 1; }
        fi
        install -m 0400 -o root -g root "$RP_TMP" "$REPORT_PWFILE"
        rm -f "$RP_TMP"
        unset RP_PW RP_HASH BODY
      }
      if [ "$RP_EXISTS" = "no" ]; then
        if new_report_secret create; then
          echo "created $REPORT_ADDR mailbox"
          # An RCPT for $REPORT_ADDR between the postmaster PATCH and this
          # create is cached as invalid for 1 h; a restart clears it.
          RESTART_STALWART=yes
        else
          echo "WARN: failed to create $REPORT_NAME (another principal may already own $REPORT_ADDR, e.g. the postmaster list)" >&2
        fi
      elif [ "$RP_TYPE" != "individual" ]; then
        echo "WARN: $REPORT_NAME exists as '$RP_TYPE', not an individual mailbox; not converting" >&2
      else
        # roles repairs a principal made without one: without "user" it
        # cannot receive mail or log in.
        BODY=$(jq -nc --arg email "$REPORT_ADDR" --arg urn "$MANAGED_URN" \
          '[{action:"set",field:"emails",value:[$email]},
            {action:"set",field:"urls",value:[$urn]},
            {action:"set",field:"roles",value:["user"]}]')
        curl -fsS --max-time 30 -u "admin:$ADMIN" -X PATCH "$API/$REPORT_NAME" \
             -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
          || echo "WARN: failed to refresh $REPORT_NAME address/urls/roles" >&2
        # Lost password file: set a new secret once. A full "set" on a
        # principal this unit owns, never a temporary add/remove (BRY-687).
        if [ ! -s "$REPORT_PWFILE" ]; then
          echo "WARN: $REPORT_PWFILE missing; setting a new $REPORT_NAME secret" >&2
          new_report_secret set || echo "WARN: failed to set a new $REPORT_NAME secret" >&2
        fi
      fi
      if curl -fsS --max-time 30 -u "admin:$ADMIN" "$API/$REPORT_NAME" \
           | jq -e --arg r "$REPORT_ADDR" \
               '.data.type == "individual"
                and ((.data.emails // []) == [$r])
                and ((.data.externalMembers // []) == [])
                and ((.data.roles // []) | index("user") != null)' \
           >/dev/null; then
        echo "dmarc-reports ok: individual mailbox $REPORT_ADDR, no forwarding"
      else
        echo "WARN: $REPORT_NAME is not an individual mailbox with only $REPORT_ADDR; reports may be forwarded or refused" >&2
      fi
      # Copy the dmarc-reports secret into $PWFILE (root:brygge 0640), the
      # map the API reads, so the reconciler can log in as dmarc-reports
      # to share its folders with admin-role users (BRY-713, ADR MAIL-7).
      # $REPORT_PWFILE stays the source; the copy follows it on every run.
      # The API never sends as this mailbox (read_only in the spec).
      # Both sides are compared inside jq, and trailing newlines are
      # removed from the source: a file restored by hand with `echo` ends
      # in a newline, which $(...) would strip from one side only, so the
      # mismatch would never be seen and the copy would keep the newline.
      if [ -s "$REPORT_PWFILE" ]; then
        if ! jq -e --arg a "$REPORT_ADDR" --rawfile p "$REPORT_PWFILE" \
             '.[$a] == ($p | sub("\n+$"; ""))' "$PWFILE" >/dev/null; then
          TMP=$(mktemp /etc/stalwart/.board-mailbox-passwords.XXXXXX)
          jq --arg a "$REPORT_ADDR" --rawfile p "$REPORT_PWFILE" '. + {($a): ($p | sub("\n+$"; ""))}' "$PWFILE" > "$TMP"
          install -m 0640 -o root -g brygge "$TMP" "$PWFILE"
          rm -f "$TMP"
          echo "copied $REPORT_NAME secret to the inbox password map"
        fi
      else
        echo "WARN: $REPORT_PWFILE missing; the admin inbox cannot show $REPORT_ADDR" >&2
      fi

      if [ ! -s "$SPEC" ]; then
        echo "No board mailboxes declared in $SPEC — done."
        restart_stalwart_if_needed
        exit 0
      fi

      # dmarc-reports@ is made above as an individual mailbox; its spec
      # entry is only for the API (BRY-713).
      jq -c --arg r "$REPORT_ADDR" '.[] | select((.address | ascii_downcase) != ($r | ascii_downcase))' "$SPEC" | while read -r ENTRY; do
        ADDR=$(printf '%s' "$ENTRY"      | jq -r '.address')
        DISP=$(printf '%s' "$ENTRY"      | jq -r '.display_name // .role')
        KIND=$(printf '%s' "$ENTRY"      | jq -r '.type // "shared"')
        MANAGED=$(printf '%s' "$ENTRY"   | jq -r '.managed // true')

        if [ "$MANAGED" != "true" ]; then
          echo "skip unmanaged: $ADDR"
          continue
        fi

        # Local part of the email is the Stalwart principal name.
        # Bash parameter expansion — avoids pulling awk into the unit path.
        NAME="''${ADDR%%@*}"

        # Stalwart 0.15: type="group" for shared mailboxes, "list" for aliases.
        case "$KIND" in
          shared) STYPE="group" ;;
          list)   STYPE="list" ;;
          *)      echo "WARN: unknown type '$KIND' for $ADDR — skipping." >&2; continue ;;
        esac

        EXISTS=$(curl -fsS -u "admin:$ADMIN" "$API/$NAME" \
                   | jq -r 'if (.data.id // null) != null then "yes" else "no" end')

        if [ "$EXISTS" = "no" ]; then
          BODY=$(jq -nc \
            --arg name "$NAME" \
            --arg type "$STYPE" \
            --arg email "$ADDR" \
            --arg desc "$DISP" \
            --arg urn "$MANAGED_URN" \
            '{type:$type, name:$name, emails:[$email], description:$desc, urls:[$urn], quota:0}')
          if curl -fsS -u "admin:$ADMIN" -X POST "$API" \
                  -H 'Content-Type: application/json' -d "$BODY" >/dev/null; then
            echo "created principal: $ADDR ($STYPE)"
          else
            echo "WARN: failed to create $ADDR" >&2
          fi
        else
          # A principal of another type is never converted here (it may
          # hold mail; only postmaster is, with an export first). Say so.
          CUR_TYPE=$(curl -fsS -u "admin:$ADMIN" "$API/$NAME" | jq -r '.data.type // ""')
          if [ -n "$CUR_TYPE" ] && [ "$CUR_TYPE" != "$STYPE" ]; then
            echo "WARN: $ADDR exists as '$CUR_TYPE' but is declared '$STYPE'; not converting" >&2
          fi
          # Idempotent: refresh the label and the ownership marker so
          # both survive manual edits. Member ACLs and the JMAP Identity
          # name are NOT touched here — the backend reconciler owns both.
          BODY=$(jq -nc \
            --arg desc "$DISP" \
            --arg urn "$MANAGED_URN" \
            '[{action:"set",field:"description",value:$desc},
              {action:"set",field:"urls",value:[$urn]}]')
          curl -fsS -u "admin:$ADMIN" -X PATCH "$API/$NAME" \
               -H 'Content-Type: application/json' -d "$BODY" >/dev/null \
            || echo "WARN: failed to refresh $ADDR description/urls" >&2
          echo "ensured principal: $ADDR ($STYPE)"
        fi

        # Service password for the JMAP reconciler (DIL-276). Generated
        # once per principal, stored alongside in $PWFILE. Stalwart
        # 0.15 doesn't expose an OAuth grant we can use for
        # admin-as-other-principal, so the reconciler authenticates
        # directly as each shared principal — same approach as the
        # SMTP relay@ account. List principals are pure forwarders —
        # no JMAP access needed, no password generated.
        if [ "$KIND" = "list" ]; then
          continue
        fi
        CUR=$(jq -r --arg a "$ADDR" '.[$a] // ""' "$PWFILE")
        if [ -z "$CUR" ]; then
          PLAIN=$(openssl rand -base64 24 | tr -d '=+/' | head -c 32)
          BODY=$(jq -nc --arg pw "$PLAIN" \
            '[{action:"set",field:"secrets",value:[$pw]}]')
          if curl -fsS -u "admin:$ADMIN" -X PATCH "$API/$NAME" \
                  -H 'Content-Type: application/json' -d "$BODY" >/dev/null; then
            TMP=$(mktemp)
            jq --arg a "$ADDR" --arg p "$PLAIN" '. + {($a): $p}' "$PWFILE" > "$TMP"
            install -m 0640 -o root -g brygge "$TMP" "$PWFILE"
            rm -f "$TMP"
            echo "generated service password: $ADDR"
          else
            echo "WARN: failed to set service password for $ADDR" >&2
          fi
        fi
      done

      restart_stalwart_if_needed
    '';
  };
}
