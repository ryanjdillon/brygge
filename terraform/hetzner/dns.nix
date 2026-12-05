{ ... }:
{
  # DNS zone managed via Hetzner Cloud API
  resource.hcloud_zone.main = {
    name = "\${var.domain}";
    mode = "primary";
    ttl  = 3600;
  };

  # A records — all point to the brygge server's IPv4 address
  resource.hcloud_zone_rrset = {
    root = {
      zone    = "\${var.domain}";
      name    = "@";
      type    = "A";
      ttl     = 300;
      records = [{ value = "\${hcloud_server.brygge.ipv4_address}"; }];
    };
    status = {
      zone    = "\${var.domain}";
      name    = "status";
      type    = "A";
      ttl     = 300;
      records = [{ value = "\${hcloud_server.brygge.ipv4_address}"; }];
    };

    # Self-hosted mail (simple-nixos-mailserver)
    mail_a = {
      zone    = "\${var.domain}";
      name    = "mail";
      type    = "A";
      ttl     = 300;
      records = [{ value = "\${hcloud_server.brygge.ipv4_address}"; }];
    };
    # SPF for the HELO name. A bounce or other DSN has an empty envelope
    # sender, so receivers check SPF on the EHLO name instead (RFC 7208
    # sections 2.3 and 2.4). Without this record those messages get
    # spf=none, which Google Postmaster Tools counts as SPF not set up.
    mail_spf = {
      zone    = "\${var.domain}";
      name    = "mail";
      type    = "TXT";
      ttl     = 300;
      records = [{ value = "\"v=spf1 a -all\""; }];
    };
    # AAAA intentionally omitted until IPv6 is configured on the host
    # interface. Hetzner allocates a /64 but the server currently has only
    # link-local IPv6 — no global address on enp1s0 under NixOS default
    # DHCP. Revisit once networking.interfaces.enp1s0.ipv6 is set up.
    webmail = {
      zone    = "\${var.domain}";
      name    = "webmail";
      type    = "A";
      ttl     = 300;
      records = [{ value = "\${hcloud_server.brygge.ipv4_address}"; }];
    };
    root_mx = {
      zone    = "\${var.domain}";
      name    = "@";
      type    = "MX";
      ttl     = 300;
      records = [{ value = "10 mail.\${var.domain}."; }];
    };
    # One rrset holds every apex TXT value, so other apex TXT records
    # (domain verifications) are appended here rather than added as a
    # separate resource, which would fight over the same rrset.
    root_spf = {
      zone    = "\${var.domain}";
      name    = "@";
      type    = "TXT";
      ttl     = 300;
      records = "\${concat([{ value = \"\\\"v=spf1 mx -all\\\"\" }], var.stripe_email_verification == \"\" ? [] : [{ value = format(\"\\\"%s\\\"\", var.stripe_email_verification) }], var.google_site_verification == \"\" ? [] : [{ value = format(\"\\\"%s\\\"\", var.google_site_verification) }])}";
    };

    # Stripe custom email domain. Stripe signs with its own selectors, so
    # these sit beside the mail server's `mail._domainkey` without
    # conflict; bounces go to `bounce.<domain>`, which points at Stripe,
    # so the apex SPF needs no Stripe include. Both DKIM (d=<domain>) and
    # SPF (MAIL FROM bounce.<domain>) align under relaxed DMARC, so the
    # existing `_dmarc` record applies unchanged.
    stripe_email_dkim = {
      for_each = "\${toset(var.stripe_email_dkim_tokens)}";
      zone     = "\${var.domain}";
      name     = "\${each.value}._domainkey";
      type     = "CNAME";
      ttl      = 300;
      records  = [{ value = "\${each.value}.dkim.custom-email-domain.stripe.com."; }];
    };
    stripe_email_bounce = {
      count   = "\${length(var.stripe_email_dkim_tokens) > 0 || var.stripe_email_verification != \"\" ? 1 : 0}";
      zone    = "\${var.domain}";
      name    = "bounce";
      type    = "CNAME";
      ttl     = 300;
      records = [{ value = "custom-email-domain.stripe.com."; }];
    };
    # Amazon SES (aws/ses.nix). Easy DKIM's three selectors, then the custom
    # MAIL FROM subdomain: its MX receives SES's bounce feedback and its
    # SPF authorises SES, so SPF aligns relaxed with the From domain. The
    # apex MX, SPF and DMARC stay as they are.
    # https://docs.aws.amazon.com/ses/latest/dg/send-email-authentication-dkim-easy.html
    # https://docs.aws.amazon.com/ses/latest/dg/mail-from.html
    # Count, not for_each: the tokens are unknown until the identity is
    # created, and for_each keys must be known at plan time.
    ses_dkim = {
      count   = "\${var.ses_enabled ? 3 : 0}";
      zone    = "\${var.domain}";
      name    = "\${element(aws_sesv2_email_identity.domain[0].dkim_signing_attributes[0].tokens, count.index)}._domainkey";
      type    = "CNAME";
      ttl     = 300;
      records = [{ value = "\${element(aws_sesv2_email_identity.domain[0].dkim_signing_attributes[0].tokens, count.index)}.\${local.ses_dkim_zone}."; }];
    };
    ses_mail_from_mx = {
      count   = "\${var.ses_enabled ? 1 : 0}";
      zone    = "\${var.domain}";
      name    = "send";
      type    = "MX";
      ttl     = 300;
      records = [{ value = "10 feedback-smtp.\${var.aws_region}.amazonses.com."; }];
    };
    ses_mail_from_spf = {
      count   = "\${var.ses_enabled ? 1 : 0}";
      zone    = "\${var.domain}";
      name    = "send";
      type    = "TXT";
      ttl     = 300;
      records = [{ value = "\"v=spf1 include:amazonses.com ~all\""; }];
    };
    mail_dkim = {
      count   = "\${var.dkim_public_value != \"\" ? 1 : 0}";
      zone    = "\${var.domain}";
      name    = "mail._domainkey";
      type    = "TXT";
      ttl     = 300;
      records = [{ value = "\${var.dkim_public_value}"; }];
    };
    # Second DKIM selector, ed25519 (BRY-696, ADR MAIL-5). Stalwart signs
    # with it only once dkim_ed25519_sign is on, after this is applied.
    # The 66-character value fits one TXT string.
    mail_dkim_ed25519 = {
      count   = "\${var.dkim_ed25519_public_key != \"\" ? 1 : 0}";
      zone    = "\${var.domain}";
      name    = "mail-ed25519._domainkey";
      type    = "TXT";
      ttl     = 300;
      records = [{ value = "\"v=DKIM1; k=ed25519; p=\${var.dkim_ed25519_public_key}\""; }];
    };
    dmarc = {
      zone    = "\${var.domain}";
      name    = "_dmarc";
      type    = "TXT";
      ttl     = 300;
      # rua must be on the sending domain so receivers don't have to
      # publish a cross-domain authorization (`_report._dmarc` TXT) on
      # their side. `dmarc-reports@<domain>` is its own mailbox, not a list
      # or alias, so reports are stored and never forwarded or parsed (ADR
      # MAIL-6). Deploy the host before you apply a change here, or
      # receivers get 550 for an address that does not exist yet.
      records = [{ value = "\"v=DMARC1; p=\${var.dmarc_policy}; rua=mailto:dmarc-reports@\${var.domain}; fo=1\""; }];
    };

    # BIMI — points receiving MTAs at the SVG to display next to
    # outbound mail. The SVG is served by the brygge API at
    # /api/v1/club/logo (the same site logo used in the navbar). Two
    # caveats worth noting:
    #
    # 1. The SVG must comply with BIMI's SVG Tiny 1.2 Portable/Secure
    #    profile (square viewBox, no scripts, no external refs,
    #    ≤32 kB). Validate with https://bimigroup.org/svg-validator/
    #    before publishing — receivers will reject a non-compliant
    #    SVG and your logo just won't render.
    #
    # 2. Gmail requires a Verified Mark Certificate (VMC) for actual
    #    inbox rendering — `a=` parameter would point at a .pem file
    #    if you ever buy one (~$1500/year, requires registered
    #    trademark). Yahoo / Apple Mail / Fastmail render without
    #    VMC; the record below is enough for them.
    bimi = {
      zone    = "\${var.domain}";
      name    = "default._bimi";
      type    = "TXT";
      ttl     = 300;
      records = [{ value = "\"v=BIMI1; l=https://\${var.domain}/api/v1/club/logo.svg\""; }];
    };
    autoconfig = {
      zone    = "\${var.domain}";
      name    = "autoconfig";
      type    = "CNAME";
      ttl     = 300;
      records = [{ value = "mail.\${var.domain}."; }];
    };
    imaps_srv = {
      zone    = "\${var.domain}";
      name    = "_imaps._tcp";
      type    = "SRV";
      ttl     = 300;
      records = [{ value = "0 0 993 mail.\${var.domain}."; }];
    };
    submission_srv = {
      zone    = "\${var.domain}";
      name    = "_submission._tcp";
      type    = "SRV";
      ttl     = 300;
      records = [{ value = "0 0 587 mail.\${var.domain}."; }];
    };

  };
}
