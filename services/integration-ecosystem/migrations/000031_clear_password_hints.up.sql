-- A password credential no longer gets a display hint. Records stored before
-- that change carry the last four characters of the password; clear them.
-- The fingerprint and the Vault secret are untouched.
UPDATE integration.connector_credentials
   SET hint_suffix = NULL
 WHERE credential_type = 'JWT_PASSWORD_GRANT'
   AND hint_suffix IS NOT NULL;
