-- Clean break for values encrypted with the raw TOTP_ENCRYPTION_KEY before
-- BRY-698 (owner decision 2026-12-05, ADR PLAT-6). The API now reads only
-- "v2:" values, sealed with a per-purpose subkey (internal/keyring).
--
-- TOTP: do what the admin TOTP disable endpoint does to the user row and
-- the recovery codes (HandleAdminDisableTOTP). Sessions and developer
-- tokens stay: the key change is not a compromise of the user. The user
-- enrols again at the next admin step-up.
--
-- Mail credentials: delete the row. The Stalwart principal and its mail
-- stay; the API gives the principal a new password and stores it again the
-- next time the user opens the inbox or logs in with a link.
--
-- Each statement skips "v2:" values, so a re-run after new enrolments is
-- harmless. The recovery codes go first, while the users to clear can
-- still be found by their secret.
DELETE FROM totp_recovery_codes
WHERE user_id IN (
    SELECT id FROM users
    WHERE totp_secret_encrypted IS NOT NULL
      AND substring(totp_secret_encrypted FROM 1 FOR 3) <> 'v2:'::bytea
);

UPDATE users
SET totp_secret_encrypted = NULL, totp_enabled = false
WHERE totp_secret_encrypted IS NOT NULL
  AND substring(totp_secret_encrypted FROM 1 FOR 3) <> 'v2:'::bytea;

DELETE FROM user_mail_credentials
WHERE substring(jmap_password_encrypted FROM 1 FOR 3) <> 'v2:'::bytea;
