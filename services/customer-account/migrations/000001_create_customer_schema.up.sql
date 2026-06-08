CREATE SCHEMA IF NOT EXISTS customer;

-- ─── Party ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.parties (
    party_id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       UUID NOT NULL,
    brand_id        UUID NOT NULL,
    party_type      VARCHAR(50)  NOT NULL,
    first_name      VARCHAR(255),
    middle_name     VARCHAR(255),
    last_name       VARCHAR(255),
    legal_name      VARCHAR(500),
    date_of_birth   DATE,
    status          VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE',
    trace_id        VARCHAR(255),
    correlation_id  VARCHAR(255),
    evidence_id     VARCHAR(255),
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_party_type   CHECK (party_type IN ('INDIVIDUAL','BUSINESS','GOVERNMENT','PARTNER','RESELLER')),
    CONSTRAINT chk_party_status CHECK (status IN ('ACTIVE','INACTIVE','SUSPENDED'))
);

CREATE INDEX IF NOT EXISTS idx_parties_tenant       ON customer.parties (tenant_id);
CREATE INDEX IF NOT EXISTS idx_parties_tenant_brand ON customer.parties (tenant_id, brand_id);

-- ─── Customer ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.customers (
    customer_id      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    party_id         UUID NOT NULL REFERENCES customer.parties(party_id) ON DELETE RESTRICT,
    tenant_id        UUID NOT NULL,
    brand_id         UUID NOT NULL,
    customer_type    VARCHAR(50)  NOT NULL,
    segment          VARCHAR(100),
    risk_level       VARCHAR(50)  NOT NULL DEFAULT 'STANDARD',
    lifecycle_status VARCHAR(50)  NOT NULL DEFAULT 'DRAFT',
    kyc_status       VARCHAR(50)  NOT NULL DEFAULT 'PENDING',
    trace_id         VARCHAR(255),
    correlation_id   VARCHAR(255),
    evidence_id      VARCHAR(255),
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_customer_type      CHECK (customer_type IN ('RETAIL','ENTERPRISE','WHOLESALE','PARTNER','GOVERNMENT')),
    CONSTRAINT chk_customer_lifecycle CHECK (lifecycle_status IN ('DRAFT','PENDING_KYC','ACTIVE','SUSPENDED','TERMINATED')),
    CONSTRAINT chk_customer_kyc       CHECK (kyc_status IN ('PENDING','IN_PROGRESS','APPROVED','REJECTED')),
    CONSTRAINT chk_risk_level         CHECK (risk_level IN ('LOW','STANDARD','HIGH','VERY_HIGH'))
);

CREATE INDEX IF NOT EXISTS idx_customers_tenant        ON customer.customers (tenant_id);
CREATE INDEX IF NOT EXISTS idx_customers_party         ON customer.customers (party_id);
CREATE INDEX IF NOT EXISTS idx_customers_tenant_status ON customer.customers (tenant_id, lifecycle_status);

-- ─── Account ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.accounts (
    account_id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id       UUID NOT NULL REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    tenant_id         UUID NOT NULL,
    brand_id          UUID NOT NULL,
    account_number    VARCHAR(100) NOT NULL,
    account_type      VARCHAR(50)  NOT NULL,
    currency_code     CHAR(3)      NOT NULL DEFAULT 'USD',
    account_status    VARCHAR(50)  NOT NULL DEFAULT 'CREATED',
    credit_limit      NUMERIC(18,4),
    parent_account_id UUID REFERENCES customer.accounts(account_id) ON DELETE SET NULL,
    trace_id          VARCHAR(255),
    correlation_id    VARCHAR(255),
    evidence_id       VARCHAR(255),
    created_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_account_type   CHECK (account_type IN ('RETAIL','ENTERPRISE','WHOLESALE','PARTNER','GOVERNMENT','DEPARTMENT')),
    CONSTRAINT chk_account_status CHECK (account_status IN ('CREATED','ACTIVE','SUSPENDED','CLOSED'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_number_tenant ON customer.accounts (account_number, tenant_id);
CREATE INDEX IF NOT EXISTS idx_accounts_customer ON customer.accounts (customer_id);
CREATE INDEX IF NOT EXISTS idx_accounts_tenant   ON customer.accounts (tenant_id);
CREATE INDEX IF NOT EXISTS idx_accounts_parent   ON customer.accounts (parent_account_id);

-- ─── Contact Method ───────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.contact_methods (
    contact_method_id      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    party_id               UUID NOT NULL REFERENCES customer.parties(party_id) ON DELETE CASCADE,
    contact_type           VARCHAR(50)  NOT NULL,
    contact_value          VARCHAR(500) NOT NULL,
    is_primary             BOOLEAN NOT NULL DEFAULT FALSE,
    is_verified            BOOLEAN NOT NULL DEFAULT FALSE,
    verification_timestamp TIMESTAMP WITH TIME ZONE,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_contact_type CHECK (contact_type IN ('EMAIL','MOBILE','PHONE','WHATSAPP'))
);

CREATE INDEX IF NOT EXISTS idx_contact_methods_party ON customer.contact_methods (party_id);

-- ─── Address ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.addresses (
    address_id     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    party_id       UUID NOT NULL REFERENCES customer.parties(party_id) ON DELETE CASCADE,
    address_type   VARCHAR(50)  NOT NULL,
    country_code   CHAR(2)      NOT NULL,
    state          VARCHAR(255),
    city           VARCHAR(255),
    postal_code    VARCHAR(50),
    address_line_1 VARCHAR(500) NOT NULL,
    address_line_2 VARCHAR(500),
    is_primary     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_address_type CHECK (address_type IN ('BILLING','SHIPPING','BUSINESS','RESIDENTIAL'))
);

CREATE INDEX IF NOT EXISTS idx_addresses_party ON customer.addresses (party_id);

-- ─── Customer Relationship ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.customer_relationships (
    relationship_id    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source_customer_id UUID NOT NULL REFERENCES customer.customers(customer_id) ON DELETE CASCADE,
    target_customer_id UUID NOT NULL REFERENCES customer.customers(customer_id) ON DELETE CASCADE,
    relationship_type  VARCHAR(50) NOT NULL,
    created_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_relationship_type  CHECK (relationship_type IN ('PARENT','CHILD','PARTNER','RESELLER','EMPLOYEE')),
    CONSTRAINT uq_customer_relationship UNIQUE (source_customer_id, target_customer_id, relationship_type)
);

CREATE INDEX IF NOT EXISTS idx_relationships_source ON customer.customer_relationships (source_customer_id);
CREATE INDEX IF NOT EXISTS idx_relationships_target ON customer.customer_relationships (target_customer_id);

-- ─── Customer Preference ──────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.customer_preferences (
    preference_id    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id      UUID NOT NULL REFERENCES customer.customers(customer_id) ON DELETE CASCADE,
    preference_key   VARCHAR(255) NOT NULL,
    preference_value TEXT         NOT NULL,
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_customer_preference UNIQUE (customer_id, preference_key)
);

CREATE INDEX IF NOT EXISTS idx_preferences_customer ON customer.customer_preferences (customer_id);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer.outbox (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(255) NOT NULL,
    payload_json   JSONB        NOT NULL,
    status         VARCHAR(50)  NOT NULL DEFAULT 'PENDING',
    created_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_outbox_status CHECK (status IN ('PENDING','PROCESSED','FAILED'))
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending ON customer.outbox (status, created_at) WHERE status = 'PENDING';
