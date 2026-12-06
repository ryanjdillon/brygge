{
  lib,
  buildGoModule,
  buildNpmPackage,
  nodejs_22,
  runCommand,
  typst,
  inter,
  dejavu_fonts,
  python3Packages,
}:

let
  # Only backend/ goes into the Go build source, and only backend/migrations
  # into the runtime closure. The whole repo must never reach the store as a
  # runtime dependency: the working copy holds terraform/terraform.tfvars.json
  # with real secrets, and the deployed /nix/store is world-readable (BRY-699).
  backendSrc = lib.fileset.toSource {
    root = ../.;
    fileset = ../backend;
  };
  migrationsSrc = lib.cleanSource ../backend/migrations;

  frontend = buildNpmPackage {
    pname = "brygge-frontend";
    version = "0.1.0";

    src = lib.cleanSource ../frontend;

    nodejs = nodejs_22;

    npmDepsHash = "sha256-KSFSHhtjCWdshZskd3CjT3gTMlSgAIlQif8MediuKHQ=";

    installPhase = ''
      runHook preInstall
      mkdir -p $out
      cp -r dist/. $out/
      runHook postInstall
    '';
  };

  # The faktura PDF renderer (BRY-739) runs typst with only these fonts
  # (--ignore-system-fonts). Subset at build time with fontTools, so the
  # closure holds a few small files instead of all of inter and dejavu_fonts:
  # the three Inter weights faktura.typ uses (Regular, SemiBold, Bold: faces
  # 0, 12 and 14 of Inter.ttc 4.1) and DejaVu Sans Mono for the account
  # number and KID, each cut to Basic Latin, Latin-1, Latin Extended-A
  # (names from other European languages), General Punctuation, the euro and
  # trademark signs and the minus sign. Every OpenType feature is kept
  # (tabular figures among them). A character outside the set falls back to
  # typst's built-in fonts.
  fakturaFontUnicodes = "U+0020-007E,U+00A0-017F,U+2000-206F,U+20AC,U+2122,U+2212";
  fakturaFonts = runCommand "brygge-faktura-fonts" {
    nativeBuildInputs = [ python3Packages.fonttools ];
  } ''
    mkdir -p $out
    subset() {
      pyftsubset "$1" --font-number="$2" --output-file="$out/$3" \
        --unicodes="${fakturaFontUnicodes}" --layout-features='*' --no-hinting
    }
    subset ${inter}/share/fonts/truetype/Inter.ttc 0 Inter-Regular.ttf
    subset ${inter}/share/fonts/truetype/Inter.ttc 12 Inter-SemiBold.ttf
    subset ${inter}/share/fonts/truetype/Inter.ttc 14 Inter-Bold.ttf
    subset ${dejavu_fonts}/share/fonts/truetype/DejaVuSansMono.ttf 0 DejaVuSansMono.ttf
  '';

  # Shared Go build attributes for every brygge binary.
  goCommon = {
    version = "0.1.0";
    src = backendSrc;
    modRoot = "backend";
    vendorHash = null;
    ldflags = [
      "-s"
      "-w"
    ];
    env.CGO_ENABLED = "0";
    # The Go tests run in CI's test-go job, against Postgres; the default
    # checkPhase would compile the packages a second time to rerun them.
    doCheck = false;
    # The embed target must exist even for binaries that never serve the
    # SPA, so the //go:embed directive resolves whenever internal/web is
    # pulled into the build graph.
    preBuild = ''
      mkdir -p internal/web/dist
      cp -r ${frontend}/. internal/web/dist/
    '';
  };

  # Operational one-shot tools (seed, data backfills, cutovers). Built as
  # a separate package so they stay OUT of the deployed system closure —
  # none run as a service, so shipping them to the server on every deploy
  # only inflated the pushed closure. Run them on demand instead:
  #   nix run .#seed
  #   nix run .#vipps-cutover
  tools = buildGoModule (
    goCommon
    // {
      pname = "brygge-tools";
      subPackages = [
        "cmd/seed"
        "cmd/vipps-cutover"
        "cmd/vipps-audit"
        "cmd/vipps-webhook-register"
        "cmd/vipps-report"
      ];
      postInstall = ''
        mv $out/bin/seed $out/bin/brygge-seed
      '';
    }
  );
in
buildGoModule (
  goCommon
  // {
    pname = "brygge";

    subPackages = [ "cmd/api" ];

    # The faktura PDF renderer finds typst and its fonts at these store
    # paths; the strings in the binary make both runtime dependencies of
    # the package (BRY-739). BRYGGE_TYPST / BRYGGE_FAKTURA_FONTS override.
    ldflags = goCommon.ldflags ++ [
      "-X github.com/brygge-klubb/brygge/internal/finance.typstBin=${typst}/bin/typst"
      "-X github.com/brygge-klubb/brygge/internal/finance.fakturaFonts=${fakturaFonts}"
    ];

    postInstall = ''
      mv $out/bin/api $out/bin/brygge
    '';

    passthru = {
      inherit frontend tools fakturaFonts typst;
      migrations = "${migrationsSrc}";
    };

    meta = with lib; {
      description = "Brygge — harbor club platform (Go API + embedded Vue SPA)";
      homepage = "https://github.com/brygge-klubb/brygge";
      license = licenses.mit;
      mainProgram = "brygge";
      platforms = platforms.linux;
    };
  }
)
