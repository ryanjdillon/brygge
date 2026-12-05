{ ... }:
{
  variable = {
    hcloud_token = {
      type      = "string";
      sensitive = true;
      description = "Hetzner Cloud API token (dual-purpose: cloud + DNS).";
    };

    admin_email = {
      type        = "string";
      description = "Admin email. Used as ACME contact for Let's Encrypt.";
    };

    admin_ssh_keys = {
      type        = "list(string)";
      description = "SSH public keys authorized as root on the NixOS host and attached to the Hetzner project for rescue-mode bootstrap.";
    };

    hetzner_s3_access_key = {
      type        = "string";
      sensitive   = true;
      description = "Hetzner Object Storage access key (used for Terraform state backend).";
    };
    hetzner_s3_secret_key = {
      type        = "string";
      sensitive   = true;
      description = "Hetzner Object Storage secret key.";
    };
    s3_bucket = {
      type        = "string";
      description = "S3 bucket name for Terraform state.";
    };
    s3_bucket_docs = {
      type        = "string";
      description = "S3 bucket name for document uploads (used by the brygge app as S3_BUCKET_DOCS).";
    };
    s3_bucket_backups = {
      type        = "string";
      description = "S3 bucket name for automated database backups.";
    };
    s3_bucket_legal = {
      type        = "string";
      description = "S3 bucket name for legal/financial documents (invoices, receipts). Norwegian bokføringsloven §13 requires 5-year retention.";
    };
    s3_endpoint = {
      type        = "string";
      description = "S3-compatible endpoint URL (e.g. https://nbg1.your-objectstorage.com).";
    };

    domain = {
      type        = "string";
      description = "Primary domain for the club (e.g. klubb.no).";
    };

    server_name = {
      type        = "string";
      default     = "brygge";
      description = "Hetzner server name and NixOS hostname.";
    };
    server_type = {
      type        = "string";
      default     = "cx23";
      description = "Hetzner server type (cx23 = x86_64, 2 vCPU, 4 GB RAM, 40 GB disk).";
    };
    location = {
      type        = "string";
      default     = "nbg1";
      description = "Hetzner datacenter (fsn1=Falkenstein, nbg1=Nuremberg, hel1=Helsinki).";
    };
    image = {
      type        = "string";
      default     = "debian-12";
      description = "Initial image (replaced by NixOS via nixos-anywhere post-bootstrap).";
    };
    timezone = {
      type        = "string";
      default     = "Europe/Oslo";
      description = "IANA timezone for the host (systemd time.timeZone).";
    };

    # Read only by the NixOS flake; declared so Terraform doesn't warn about
    # an undeclared variable in the shared tfvars file.
    tailnet_domain = {
      type        = "string";
      default     = "";
      description = "Tailnet DNS suffix (MagicDNS) the host's resolver forwards to 100.100.100.100, so the OTel collector's upstream endpoint resolves. Empty disables the forward.";
    };

    # Self-hosted mail (Stalwart)
    dkim_public_value = {
      type        = "string";
      default     = "";
      description = "DKIM RSA public key TXT record value for selector `mail._domainkey`: `v=DKIM1; k=rsa; p=<base64>` as two quoted strings. Empty until the first deploy has created the `mail` signature in Stalwart — fetch it with `stalwart-cli dkim get-public-key mail` (docs/developer/mail/setup.md § 4), then tf-apply. Empty publishes nothing.";
    };
    dkim_ed25519_public_key = {
      type        = "string";
      default     = "";
      description = "Bare base64 ed25519 DKIM public key of Stalwart's `mail-ed25519` signature, as `stalwart-cli dkim get-public-key mail-ed25519` prints it. Published as `v=DKIM1; k=ed25519; p=<key>` at `mail-ed25519._domainkey`. Empty publishes nothing.";
      validation = {
        condition     = "\${var.dkim_ed25519_public_key == \"\" || can(regex(\"^[A-Za-z0-9+/]{43}=$\", var.dkim_ed25519_public_key))}";
        error_message = "dkim_ed25519_public_key must be the bare 44-character base64 key, without v=DKIM1, k= or p=.";
      };
    };
    # Read by the flake (clubConfig.dkimEd25519Sign), not by any resource:
    # it is declared so the shared tfvars file carries no undeclared key.
    dkim_ed25519_sign = {
      type        = "bool";
      default     = false;
      description = "Sign outbound mail with the ed25519 DKIM key as well as RSA. Turn on only after tf-apply has published dkim_ed25519_public_key, then deploy. Consumed by nix/host.nix; Terraform does not use it.";
    };
    dmarc_policy = {
      type        = "string";
      default     = "quarantine";
      description = "DMARC policy: none | quarantine | reject. Start with quarantine; tighten to reject once deliverability is proven.";
    };

    # Stripe custom email domain: Stripe sends receipts from the club's domain.
    stripe_email_verification = {
      type        = "string";
      default     = "";
      description = "Full `stripe-verification=…` value from Stripe's \"Connect your domain\" dialog, published as an apex TXT record next to SPF. Empty publishes nothing.";
      validation = {
        condition     = "\${var.stripe_email_verification == \"\" || can(regex(\"^stripe-verification=[A-Za-z0-9]+$\", var.stripe_email_verification))}";
        error_message = "stripe_email_verification must be the bare stripe-verification=<value> string, without quotes.";
      };
    };
    google_site_verification = {
      type        = "string";
      default     = "";
      description = "Full `google-site-verification=…` value from Google Postmaster Tools, published as an apex TXT record next to SPF. Empty publishes nothing.";
      validation = {
        condition     = "\${var.google_site_verification == \"\" || can(regex(\"^google-site-verification=[A-Za-z0-9_-]+$\", var.google_site_verification))}";
        error_message = "google_site_verification must be the bare google-site-verification=<value> string, without quotes.";
      };
    };
    stripe_email_dkim_tokens = {
      type        = "list(string)";
      default     = [ ];
      description = "The DKIM selector tokens from Stripe's \"Connect your domain\" dialog (the part before `._domainkey`). Each is published as `<token>._domainkey` CNAME → `<token>.dkim.custom-email-domain.stripe.com.`. Setting either Stripe email variable also publishes the `bounce` CNAME.";
      validation = {
        condition     = "\${alltrue([for t in var.stripe_email_dkim_tokens : can(regex(\"^[a-z0-9]+$\", t))])}";
        error_message = "stripe_email_dkim_tokens must hold only the token, without the ._domainkey suffix.";
      };
    };

    # Identity that names per-club cloud resources (e.g. the SES
    # configuration set `brygge-<slug>`). The flake reads the same key
    # for CLUB_SLUG, so both sides derive identical names without
    # copying Terraform outputs into nix.
    club_slug = {
      type        = "string";
      default     = "brygge";
      description = "Short club identifier; matches the flake's clubConfig.slug fallback.";
      validation = {
        condition     = "\${can(regex(\"^[a-z0-9-]*$\", var.club_slug))}";
        error_message = "club_slug may hold only lowercase letters, digits and hyphens (it is embedded in AWS resource names).";
      };
    };

    # Amazon SES app mail (BRY-588). Kept separate from the Hetzner S3
    # keys: the tf wrappers export those as AWS_* for the state backend,
    # and the aws provider must never pick them up.
    ses_enabled = {
      type        = "bool";
      default     = false;
      description = "Create the SES identity, configuration set, SNS/SQS delivery-event pipeline, app IAM user and the matching DNS records. False creates nothing on AWS. Once applied, keep it true: switching it off fails the plan (prevent_destroy) rather than tearing SES down; ses_sending is the cutover/rollback switch.";
    };
    # Read by the flake (clubConfig.sesSending), not by any resource: it is
    # declared so the shared tfvars file carries no undeclared key.
    ses_sending = {
      type        = "bool";
      default     = false;
      description = "Send app mail through SES (EMAIL_PROVIDER=ses) once ses_enabled infrastructure is verified. Consumed by nix/host.nix; Terraform does not use it.";
    };
    # Read by the flake (clubConfig.sshUser) and the justfile, not by any
    # resource; declared so the shared tfvars file carries no undeclared key.
    ssh_user = {
      type        = "string";
      default     = "root";
      description = "Account deploy tooling logs into over SSH. Consumed by flake.nix and the justfile; Terraform does not use it.";
    };
    aws_access_key = {
      type        = "string";
      sensitive   = true;
      default     = "";
      description = "Access key of the AWS principal Terraform uses to manage SES/SNS/SQS/IAM (an admin/bootstrap key, not Brygge's runtime key).";
    };
    aws_secret_key = {
      type        = "string";
      sensitive   = true;
      default     = "";
      description = "Secret for aws_access_key.";
    };
    aws_region = {
      type        = "string";
      default     = "eu-north-1";
      description = "AWS region for SES and the delivery-event pipeline. Also selects the MAIL FROM feedback MX host.";
    };

    # Shared role-mapped board mailboxes (DIL-275/276). Reader ACLs are
    # reconciled from `user_roles` by the Brygge backend; this variable
    # only declares the principals and role mapping.
    board_mailboxes = {
      type = "list(object({"
        + "address = string,"
        + "role = optional(string, \"\"),"
        + "display_name = string,"
        + "type = string,"
        + "send_as = optional(bool, false),"
        + "bcc_members = optional(bool, false),"
        + "from_brand_only = optional(bool, false),"
        + "receives_bounces = optional(bool, false),"
        + "retention_days = optional(number),"
        + "managed = optional(bool, true)"
        + "}))";
      default     = [];
      description = "Role-mapped board mailboxes (e.g. kasserar@, styre@). `type=shared` participates in role-gated ACL reconciliation; `type=list` is a pure alias. At most one `type=shared` entry may set `receives_bounces` to receive bounces for the app's mail (default postmaster@).";
    };
  };
}
