{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.brygge.backup;
  parentCfg = config.services.brygge;

  # pg_dump must come from the same major version as the server. An
  # unpinned pkgs.postgresql tracks nixpkgs (newer than the server), and its
  # archives can't be read by the server's own pg_restore, so a restore on
  # the host would fail.
  pgPackage = config.services.postgresql.package;

  # rclone rather than minio-client: mc is abandoned upstream and nixpkgs
  # refuses to evaluate it.
  commonInputs = [
    pgPackage
    pkgs.rclone
    pkgs.coreutils
    pkgs.curl
  ];

  gfsBackupScript = pkgs.writeShellApplication {
    name = "brygge-backup";

    runtimeInputs = commonInputs;

    text = ''
      set -euo pipefail

      : "''${DATABASE_URL:?DATABASE_URL must be set}"
      : "''${BACKUP_S3_ACCESS_KEY:?BACKUP_S3_ACCESS_KEY must be set}"
      : "''${BACKUP_S3_SECRET_KEY:?BACKUP_S3_SECRET_KEY must be set}"

      S3_ENDPOINT="''${BACKUP_S3_ENDPOINT:-${cfg.s3Endpoint}}"
      S3_BUCKET="''${BACKUP_S3_BUCKET:-${cfg.s3Bucket}}"
      S3_PREFIX="''${BACKUP_S3_PREFIX:-${cfg.s3Prefix}}"

      KEEP_DAILY="''${BACKUP_KEEP_DAILY:-${toString cfg.retention.daily}}"
      KEEP_WEEKLY="''${BACKUP_KEEP_WEEKLY:-${toString cfg.retention.weekly}}"
      KEEP_MONTHLY="''${BACKUP_KEEP_MONTHLY:-${toString cfg.retention.monthly}}"

      TIMESTAMP="$(date -u +%Y%m%d-%H%M%S)"
      DOW="$(date -u +%u)"
      DOM="$(date -u +%d)"

      FILENAME="brygge-''${TIMESTAMP}.dump"

      PREFIXES=("daily")
      if [[ "''${DOW}" == "1" ]]; then
        PREFIXES+=("weekly")
      fi
      if [[ "''${DOM}" == "01" ]]; then
        PREFIXES+=("monthly")
      fi

      WORKDIR="$(mktemp -d)"
      trap 'rm -rf "''${WORKDIR}"' EXIT
      DUMPFILE="''${WORKDIR}/''${FILENAME}"

      echo "brygge-backup: dumping database…"
      pg_dump \
        --format=custom \
        --compress=9 \
        --no-owner \
        --no-privileges \
        "''${DATABASE_URL}" \
        --file="''${DUMPFILE}"
      echo "brygge-backup: dump complete ($(du -h "''${DUMPFILE}" | cut -f1))"

      # The remote is defined entirely by environment. The empty config file
      # keeps rclone from looking in $HOME (the unit runs with ProtectHome).
      export RCLONE_CONFIG="''${WORKDIR}/rclone.conf"
      : > "''${RCLONE_CONFIG}"
      export RCLONE_CONFIG_BRYGGEBACKUP_TYPE=s3
      export RCLONE_CONFIG_BRYGGEBACKUP_PROVIDER=Other
      export RCLONE_CONFIG_BRYGGEBACKUP_ENDPOINT="''${S3_ENDPOINT}"
      export RCLONE_CONFIG_BRYGGEBACKUP_ACCESS_KEY_ID="''${BACKUP_S3_ACCESS_KEY}"
      export RCLONE_CONFIG_BRYGGEBACKUP_SECRET_ACCESS_KEY="''${BACKUP_S3_SECRET_KEY}"
      # The bucket already exists; the key may not be allowed to create one.
      export RCLONE_CONFIG_BRYGGEBACKUP_NO_CHECK_BUCKET=true

      for PREFIX in "''${PREFIXES[@]}"; do
        DEST="bryggebackup:''${S3_BUCKET}/''${S3_PREFIX}/''${PREFIX}/''${FILENAME}"
        echo "brygge-backup: uploading to ''${DEST}…"
        rclone copyto --quiet "''${DUMPFILE}" "''${DEST}"
        echo "brygge-backup: upload OK → ''${PREFIX}/"
      done

      prune_tier() {
        local prefix="''${1}"
        local keep="''${2}"

        mapfile -t OBJECTS < <(
          rclone lsf --files-only "bryggebackup:''${S3_BUCKET}/''${S3_PREFIX}/''${prefix}/" 2>/dev/null \
            | sort -r
        )

        local total="''${#OBJECTS[@]}"
        if [[ "''${total}" -le "''${keep}" ]]; then
          echo "brygge-backup: ''${prefix}/ has ''${total} object(s), keep=''${keep} — nothing to prune"
          return
        fi

        local to_remove=$(( total - keep ))
        echo "brygge-backup: ''${prefix}/ has ''${total} object(s), pruning ''${to_remove} (keep=''${keep})"

        for (( i=keep; i<total; i++ )); do
          local obj="''${OBJECTS[''${i}]}"
          rclone deletefile --quiet "bryggebackup:''${S3_BUCKET}/''${S3_PREFIX}/''${prefix}/''${obj}"
          echo "brygge-backup: removed ''${prefix}/''${obj}"
        done
      }

      prune_tier "daily"   "''${KEEP_DAILY}"
      prune_tier "weekly"  "''${KEEP_WEEKLY}"
      prune_tier "monthly" "''${KEEP_MONTHLY}"

      if [[ -n "''${BACKUP_HEALTH_PING_URL:-}" ]]; then
        echo "brygge-backup: pinging health check URL…"
        curl -fsS "''${BACKUP_HEALTH_PING_URL}" > /dev/null
        echo "brygge-backup: health ping OK"
      fi

      echo "brygge-backup: all done."
    '';
  };

  preDeployScript = pkgs.writeShellApplication {
    name = "brygge-pre-deploy-backup";

    runtimeInputs = [ pgPackage pkgs.coreutils ];

    text = ''
      set -euo pipefail

      : "''${DATABASE_URL:?DATABASE_URL must be set}"

      LOCAL_DIR="${cfg.preDeployBackup.localDir}"
      KEEP="${toString cfg.preDeployBackup.keep}"

      TIMESTAMP="$(date -u +%Y%m%d-%H%M%S)"
      DUMPFILE="''${LOCAL_DIR}/brygge-predeploy-''${TIMESTAMP}.dump"

      mkdir -p "''${LOCAL_DIR}"

      echo "brygge-pre-deploy-backup: dumping database…"
      pg_dump \
        --format=custom \
        --compress=9 \
        --no-owner \
        --no-privileges \
        "''${DATABASE_URL}" \
        --file="''${DUMPFILE}"
      echo "brygge-pre-deploy-backup: dump complete ($(du -h "''${DUMPFILE}" | cut -f1))"

      # Prune oldest dumps beyond keep count.
      mapfile -t ALL < <(ls -t "''${LOCAL_DIR}"/brygge-predeploy-*.dump 2>/dev/null || true)
      TOTAL="''${#ALL[@]}"
      if [[ "''${TOTAL}" -gt "''${KEEP}" ]]; then
        TO_REMOVE=$(( TOTAL - KEEP ))
        echo "brygge-pre-deploy-backup: pruning ''${TO_REMOVE} old dump(s) (keep=''${KEEP})"
        for (( i=KEEP; i<TOTAL; i++ )); do
          rm -f "''${ALL[''${i}]}"
          echo "brygge-pre-deploy-backup: removed ''${ALL[''${i}]}"
        done
      fi

      echo "brygge-pre-deploy-backup: done. Latest: ''${DUMPFILE}"
    '';
  };

in
{
  options.services.brygge.backup = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Enable automated scheduled Postgres backups to S3-compatible storage.";
    };

    s3Endpoint = lib.mkOption {
      type = lib.types.str;
      example = "https://nbg1.your-objectstorage.com";
      description = "S3-compatible endpoint URL.";
    };

    s3Bucket = lib.mkOption {
      type = lib.types.str;
      example = "brygge-backups";
      description = "S3 bucket name.";
    };

    s3Prefix = lib.mkOption {
      type = lib.types.str;
      default = "backups";
      example = "brygge/backups";
      description = ''
        Key prefix inside the bucket. GFS dumps land at
        <s3Prefix>/daily/, <s3Prefix>/weekly/, <s3Prefix>/monthly/.
        Use a non-empty prefix when sharing a bucket with other data
        (e.g. Terraform state).
      '';
    };

    s3AccessKey = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = ''
        S3 access key ID. Leave it empty and set BACKUP_S3_ACCESS_KEY in
        environmentFile. A value here goes into the systemd environment, and
        so into the world-readable /nix/store (BRY-699).
      '';
    };

    s3SecretKey = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = ''
        S3 secret access key. Leave it empty and set BACKUP_S3_SECRET_KEY in
        environmentFile; see s3AccessKey.
      '';
    };

    databaseUrl = lib.mkOption {
      type = lib.types.str;
      default = parentCfg.databaseUrl;
      defaultText = lib.literalExpression "config.services.brygge.databaseUrl";
      description = "Postgres DSN used by pg_dump.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.path;
      default = parentCfg.environmentFile;
      defaultText = lib.literalExpression "config.services.brygge.environmentFile";
      description = ''
        systemd EnvironmentFile supplying S3 credentials.

        Required keys:
          BACKUP_S3_ACCESS_KEY
          BACKUP_S3_SECRET_KEY
      '';
    };

    schedule = lib.mkOption {
      type = lib.types.str;
      default = "*-*-* 02:30:00";
      description = "systemd OnCalendar expression for the nightly GFS backup timer.";
    };

    retention = lib.mkOption {
      description = "GFS retention counts per tier.";
      default = { };
      type = lib.types.submodule {
        options = {
          daily = lib.mkOption {
            type = lib.types.ints.positive;
            default = 7;
            description = "Daily backups to keep.";
          };
          weekly = lib.mkOption {
            type = lib.types.ints.positive;
            default = 4;
            description = "Weekly backups to keep (written on Mondays).";
          };
          monthly = lib.mkOption {
            type = lib.types.ints.positive;
            default = 12;
            description = "Monthly backups to keep (written on the 1st).";
          };
        };
      };
    };

    healthPingUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Uptime-Kuma push URL pinged on successful GFS backup. Null disables.";
    };

    preDeployBackup = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Enable the brygge-pre-deploy-backup oneshot service.
          The deploy script starts this before deploy-rs so there is
          always a quiesced snapshot to roll back to if a migration
          goes wrong.
        '';
      };

      localDir = lib.mkOption {
        type = lib.types.str;
        default = "/var/lib/brygge/backups/pre-deploy";
        description = "Directory on the server where pre-deploy dumps are stored.";
      };

      keep = lib.mkOption {
        type = lib.types.ints.positive;
        default = 10;
        description = "Number of pre-deploy dumps to keep on the server.";
      };
    };
  };

  config = lib.mkIf cfg.enable {

    # A key set here lands in the world-readable /nix/store (BRY-699).
    assertions = [
      {
        assertion = cfg.s3AccessKey == "" && cfg.s3SecretKey == "";
        message = "services.brygge.backup.s3AccessKey/s3SecretKey put the S3 keys in /nix/store. Set BACKUP_S3_ACCESS_KEY and BACKUP_S3_SECRET_KEY in the environment file instead.";
      }
    ];

    # ── Nightly GFS backup → S3 ──────────────────────────────────────────
    systemd.services.brygge-backup = {
      description = "brygge — S3 database backup (pg_dump custom format, GFS retention)";

      after = [ "postgresql.service" "network-online.target" ];
      requires = [ "postgresql.service" ];
      wants = [ "network-online.target" ];

      environment = {
        DATABASE_URL = cfg.databaseUrl;
        BACKUP_S3_ENDPOINT = cfg.s3Endpoint;
        BACKUP_S3_BUCKET = cfg.s3Bucket;
        BACKUP_S3_PREFIX = cfg.s3Prefix;
        BACKUP_KEEP_DAILY = toString cfg.retention.daily;
        BACKUP_KEEP_WEEKLY = toString cfg.retention.weekly;
        BACKUP_KEEP_MONTHLY = toString cfg.retention.monthly;
      }
      // lib.optionalAttrs (cfg.s3AccessKey != "") {
        BACKUP_S3_ACCESS_KEY = cfg.s3AccessKey;
      }
      // lib.optionalAttrs (cfg.s3SecretKey != "") {
        BACKUP_S3_SECRET_KEY = cfg.s3SecretKey;
      }
      // lib.optionalAttrs (cfg.healthPingUrl != null) {
        BACKUP_HEALTH_PING_URL = cfg.healthPingUrl;
      };

      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = false;
        User = "brygge";
        Group = "brygge";
        EnvironmentFile = cfg.environmentFile;
        ExecStart = "${gfsBackupScript}/bin/brygge-backup";

        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
        RestrictNamespaces = true;
        LockPersonality = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
      };
    };

    systemd.timers.brygge-backup = {
      description = "brygge — S3 database backup timer";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = cfg.schedule;
        Persistent = true;
        Unit = "brygge-backup.service";
      };
    };

    # ── Pre-deploy local backup ───────────────────────────────────────────
    systemd.services.brygge-pre-deploy-backup = lib.mkIf cfg.preDeployBackup.enable {
      description = "brygge — pre-deploy database snapshot (local)";

      after = [ "postgresql.service" ];
      requires = [ "postgresql.service" ];

      environment = {
        DATABASE_URL = cfg.databaseUrl;
      };

      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = false;
        User = "brygge";
        Group = "brygge";
        EnvironmentFile = cfg.environmentFile;
        ExecStart = "${preDeployScript}/bin/brygge-pre-deploy-backup";

        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [ "AF_UNIX" ];
        RestrictNamespaces = true;
        LockPersonality = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
        # ProtectSystem=strict makes the whole tree read-only except these
        # paths. systemd refuses to start the unit (exit 226/NAMESPACE) if a
        # ReadWritePaths entry does not exist, so the directory is created
        # ahead of time by the tmpfiles rules below — the script's own
        # `mkdir -p` runs too late to help.
        ReadWritePaths = [ cfg.preDeployBackup.localDir ];
      };
    };

    systemd.tmpfiles.rules = lib.mkIf cfg.preDeployBackup.enable [
      "d ${builtins.dirOf cfg.preDeployBackup.localDir} 0750 brygge brygge -"
      "d ${cfg.preDeployBackup.localDir} 0750 brygge brygge -"
    ];
  };
}
