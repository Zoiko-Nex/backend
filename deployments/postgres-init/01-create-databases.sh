#!/bin/bash
set -e
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
    CREATE DATABASE identity_db;
    CREATE DATABASE customer_db;
    CREATE DATABASE catalogue_db;
    CREATE DATABASE ordering_db;
    CREATE DATABASE rating_db;
    CREATE DATABASE tax_db;
    CREATE DATABASE fraud_db;
    CREATE DATABASE kyc_db;
    CREATE DATABASE billing_db;
    CREATE DATABASE payments_db;
    CREATE DATABASE integration_db;
    CREATE DATABASE evidence_db;
    CREATE DATABASE finance_db;
    CREATE DATABASE reporting_db;
    CREATE DATABASE assurance_db;
    CREATE DATABASE settlement_db;
    CREATE DATABASE dunning_db;
    CREATE DATABASE usage_db;
EOSQL
