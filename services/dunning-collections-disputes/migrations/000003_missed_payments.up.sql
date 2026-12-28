-- Missed payments (backend #227): each brand's own schedule, the unpaid bills
-- that follow it, and the steps that fall due. Bills and plans stay in billing;
-- only their ids are kept here.

CREATE TABLE IF NOT EXISTS dunning.missed_payment_settings (
    tenant_id   UUID         NOT NULL,
    brand_id    UUID         NOT NULL,
    timezone    VARCHAR(64)  NOT NULL,
    enabled     BOOLEAN      NOT NULL DEFAULT FALSE,
    -- Days are counted from the bill, but never from before this date: switching
    -- the schedule on does not make an old bill due for suspension at once.
    starts_on   DATE,
    retry_days  INT[]        NOT NULL,
    suspend_day INT          NOT NULL CHECK (suspend_day > 0),
    cancel_day  INT          NOT NULL,
    approved_by VARCHAR(255) NOT NULL,
    reason      TEXT         NOT NULL,
    version     INT          NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, brand_id),
    CHECK (cancel_day > suspend_day),
    CHECK (NOT enabled OR starts_on IS NOT NULL)
);
COMMENT ON TABLE dunning.missed_payment_settings IS 'owner:dunning-collections-disputes | class:B | data_residency:required';

CREATE TABLE IF NOT EXISTS dunning.missed_payments (
    missed_payment_id     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL,
    invoice_number        VARCHAR(100) NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    outstanding_minor_units BIGINT     NOT NULL CHECK (outstanding_minor_units >= 0),
    currency_code         CHAR(3)      NOT NULL,
    -- The bill's running plans: [{subscription_id, line_reference, plan_name}].
    plans                 JSONB        NOT NULL,
    day_zero              DATE         NOT NULL,
    -- The brand's schedule on the day this bill was first missed. A later change
    -- of the brand's schedule applies to later bills only.
    retry_days            INT[]        NOT NULL,
    suspend_day           INT          NOT NULL,
    cancel_day            INT          NOT NULL,
    status                VARCHAR(20)  NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','SUSPENDED','CANCELLED','CLOSED')),
    -- Why nothing may be suspended or cancelled now; empty when nothing holds it.
    hold                  VARCHAR(20)  NOT NULL DEFAULT '' CHECK (hold IN ('','DISPUTE','UNDER_REVIEW','CHECK_FAILED')),
    suspended_on          DATE,
    paid_at               TIMESTAMPTZ,
    closed_at             TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, invoice_id)
);
COMMENT ON TABLE dunning.missed_payments IS 'owner:dunning-collections-disputes | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_missed_payments_live ON dunning.missed_payments (tenant_id, brand_id) WHERE status IN ('OPEN','SUSPENDED');

CREATE TABLE IF NOT EXISTS dunning.missed_payment_steps (
    step_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         UUID         NOT NULL,
    missed_payment_id UUID         NOT NULL REFERENCES dunning.missed_payments (missed_payment_id),
    kind              VARCHAR(20)  NOT NULL CHECK (kind IN ('RETRY','SUSPEND','CANCEL','RESTORE')),
    day               INT          NOT NULL DEFAULT 0, -- the retry's day; 0 for the others
    due_on            DATE         NOT NULL,
    status            VARCHAR(20)  NOT NULL CHECK (status IN ('TO_DO','STARTED','DONE','NOT_MADE','DROPPED')),
    note              TEXT         NOT NULL DEFAULT '',
    carrier_reference VARCHAR(255) NOT NULL DEFAULT '',
    started_by        VARCHAR(255) NOT NULL DEFAULT '',
    started_at        TIMESTAMPTZ,
    done_by           VARCHAR(255) NOT NULL DEFAULT '',
    done_at           TIMESTAMPTZ,
    evidence_id       VARCHAR(255) NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (missed_payment_id, kind, day),
    CHECK (status <> 'DONE' OR (done_by <> '' AND evidence_id <> ''))
);
COMMENT ON TABLE dunning.missed_payment_steps IS 'owner:dunning-collections-disputes | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_missed_payment_steps_open ON dunning.missed_payment_steps (tenant_id, due_on) WHERE status IN ('TO_DO','STARTED');
