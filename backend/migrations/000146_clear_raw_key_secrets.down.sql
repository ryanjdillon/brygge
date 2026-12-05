-- No-op: the cleared TOTP secrets and mail passwords cannot be restored.
-- A pre-BRY-698 build reads the result as "TOTP not enrolled" and "mail
-- not provisioned", which it handles.
SELECT 1;
