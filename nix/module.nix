{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.brygge;

  # Feature option -> the env var backend/internal/config reads. Spelled
  # out, not derived with toUpper: demoAuth must become FEATURE_DEMO_AUTH,
  # and toUpper gave FEATURE_DEMOAUTH, which Go never read (BRY-703).
  # The flake check `feature-env` fails when this list and the Go
  # envBool("FEATURE_*") calls drift apart.
  featureEnvNames = {
    bookings   = "FEATURE_BOOKINGS";
    projects   = "FEATURE_PROJECTS";
    calendar   = "FEATURE_CALENDAR";
    commerce   = "FEATURE_COMMERCE";
    accounting = "FEATURE_ACCOUNTING";
    demoAuth   = "FEATURE_DEMO_AUTH";
  };
in
{
  imports = [ ./backup.nix ];

  options.services.brygge = {
    enable = lib.mkEnableOption "brygge harbor club platform";

    package = lib.mkOption {
      type = lib.types.package;
      description = "The brygge package to use (provides /bin/brygge).";
    };

    domain = lib.mkOption {
      type = lib.types.str;
      default = "example.invalid";
      example = "klubb.no";
      description = ''
        Primary domain (used for Caddy virtualhosts, cookies, CORS, and
        email links). Override in
        nix/configuration.local.nix before deploying.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 8080;
      description = "HTTP port the API listens on (bound to 127.0.0.1).";
    };

    databaseUrl = lib.mkOption {
      type = lib.types.str;
      default = "postgres:///brygge?host=/run/postgresql&sslmode=disable";
      description = ''
        Postgres DSN. Default uses the Unix socket managed by the local
        postgresql service; override via environmentFile for remote DBs.
      '';
    };

    devQueryDatabaseUrl = lib.mkOption {
      type = lib.types.str;
      default = "postgres://brygge_dev_ro@/brygge?host=/run/postgresql&sslmode=disable";
      description = ''
        DSN for the /admin/dev/query endpoint's dedicated read-only pool.
        Connects as the restricted brygge_dev_ro LOGIN role over the Unix
        socket (peer/ident auth, no password). Kept separate from
        databaseUrl so the role is a real privilege boundary (BRY-285).
        Set to "" to disable the endpoint.
      '';
    };

    redisUrl = lib.mkOption {
      type = lib.types.str;
      default = "unix:///run/redis-brygge/redis.sock";
      description = "Redis URL. Default is the local redis-brygge unix socket.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.path;
      description = ''
        Path to a systemd EnvironmentFile containing secret values
        (TOTP_ENCRYPTION_KEY, SMTP_PASSWORD, S3_ACCESS_KEY/S3_SECRET_KEY,
        VIPPS_*, VAPID_PRIVATE_KEY, etc.).
        Must be readable only by root (chmod 0400).
      '';
    };

    extraEnvironment = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Extra non-secret environment variables.";
    };

    features = lib.mkOption {
      # Submodule with per-flag options so a host can override a single
      # flag (e.g. `services.brygge.features.accounting = true`) without
      # losing the others' defaults — which is what attrsOf-bool would do.
      type = lib.types.submodule {
        options = {
          bookings       = lib.mkOption { type = lib.types.bool; default = true;  description = "Harbor / hoist booking system."; };
          projects       = lib.mkOption { type = lib.types.bool; default = true;  description = "Project + task management."; };
          calendar       = lib.mkOption { type = lib.types.bool; default = true;  description = "Club calendar."; };
          commerce       = lib.mkOption { type = lib.types.bool; default = true;  description = "Product catalog and orders (Vipps ePayment)."; };
          accounting     = lib.mkOption { type = lib.types.bool; default = false; description = "Norwegian accounting (kontoplan, momskompensasjon)."; };
          demoAuth       = lib.mkOption { type = lib.types.bool; default = false; description = "Demo-user login (testing only — never in production)."; };
        };
      };
      default = { };
      description = "Feature flag toggles (mapped to FEATURE_* env vars by featureEnvNames).";
    };

    migrate = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Run golang-migrate against the DB before starting the API.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    users.users.brygge = {
      isSystemUser = true;
      group = "brygge";
      home = "/var/lib/brygge";
      createHome = true;
    };
    users.groups.brygge = { };

    systemd.services.brygge-migrate = lib.mkIf cfg.migrate.enable {
      description = "brygge — apply database migrations";
      wantedBy = [ "brygge.service" ];
      before = [ "brygge.service" ];
      after = [ "postgresql.service" ];
      requires = [ "postgresql.service" ];

      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = false;
        User = "brygge";
        Group = "brygge";
        EnvironmentFile = cfg.environmentFile;
      };

      environment = {
        DATABASE_URL = cfg.databaseUrl;
      };

      script = ''
        ${pkgs.go-migrate}/bin/migrate \
          -path ${cfg.package.migrations} \
          -database "''${DATABASE_URL}" \
          up

        # Rebuild the dev_masked PII-masking views (BRY-287) from the
        # current schema after the numbered migrations. Repeatable, not a
        # numbered migration, because a view freezes its referenced columns
        # and would block later ALTER COLUMN migrations. Deploy-blocking if
        # it fails — a view left stale is a drift risk for the read-only role.
        ${pkgs.postgresql_16}/bin/psql "''${DATABASE_URL}" \
          -v ON_ERROR_STOP=1 \
          -f ${cfg.package.migrations}/repeatable/dev_masked.sql
      '';
    };

    systemd.services.brygge = {
      description = "brygge — harbor club platform";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network-online.target"
        "postgresql.service"
        "redis-brygge.service"
      ] ++ lib.optional cfg.migrate.enable "brygge-migrate.service";
      requires = [
        "postgresql.service"
        "redis-brygge.service"
      ] ++ lib.optional cfg.migrate.enable "brygge-migrate.service";
      wants = [ "network-online.target" ];

      environment = {
        PORT = toString cfg.port;
        HOST = "127.0.0.1";
        DOMAIN = cfg.domain;
        DATABASE_URL = cfg.databaseUrl;
        DEV_QUERY_DATABASE_URL = cfg.devQueryDatabaseUrl;
        REDIS_URL = cfg.redisUrl;
      }
      // lib.mapAttrs' (name: envName:
        lib.nameValuePair envName (if cfg.features.${name} then "true" else "false")
      ) featureEnvNames
      // cfg.extraEnvironment;

      serviceConfig = {
        ExecStart = "${cfg.package}/bin/brygge";
        EnvironmentFile = cfg.environmentFile;

        User = "brygge";
        Group = "brygge";
        StateDirectory = "brygge";
        WorkingDirectory = "/var/lib/brygge";

        Restart = "on-failure";
        RestartSec = 5;

        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
        RestrictNamespaces = true;
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
      };
    };
  };
}
