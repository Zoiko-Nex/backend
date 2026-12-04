-- Migration: 000005_manual_fulfilment_queue.down.sql
-- Service: order-management-provisioning
--
-- Guarded rollback. Dropping the queue would destroy task state, operator
-- identity, evidence references and the audit trail of manual fulfilment, and
-- removing fulfilment_route would silently turn MANUAL records back into API
-- records that the generic activation path accepts. So the rollback REFUSES
-- while any manual fulfilment data exists. Roll back application code only, or
-- resolve the data deliberately first.

DO $$
DECLARE
    tasks   BIGINT;
    manual  BIGINT;
BEGIN
    SELECT COUNT(*) INTO tasks FROM ordering.manual_fulfilment_tasks;
    SELECT COUNT(*) INTO manual FROM ordering.provisioning_records WHERE fulfilment_route = 'MANUAL';
    IF tasks > 0 OR manual > 0 THEN
        RAISE EXCEPTION
            'refusing to roll back 000005: % manual fulfilment task(s) and % MANUAL provisioning record(s) exist. Roll back code only, or resolve them deliberately first.',
            tasks, manual;
    END IF;
END $$;

DROP TRIGGER IF EXISTS trg_manual_task_actions_append_only ON ordering.manual_fulfilment_task_actions;
DROP FUNCTION IF EXISTS ordering.manual_task_actions_append_only();
DROP TABLE IF EXISTS ordering.manual_fulfilment_task_actions;
DROP TABLE IF EXISTS ordering.manual_fulfilment_tasks;

ALTER TABLE ordering.provisioning_records
    DROP CONSTRAINT IF EXISTS uq_provisioning_provisioning_tenant;

DROP TRIGGER IF EXISTS trg_provisioning_route_immutable ON ordering.provisioning_records;
DROP FUNCTION IF EXISTS ordering.provisioning_route_immutable();

ALTER TABLE ordering.provisioning_records
    DROP CONSTRAINT IF EXISTS chk_provisioning_manual_requires_supplier,
    DROP CONSTRAINT IF EXISTS chk_provisioning_supplier_code,
    DROP CONSTRAINT IF EXISTS chk_provisioning_fulfilment_route;

ALTER TABLE ordering.provisioning_records
    DROP COLUMN IF EXISTS supplier_code,
    DROP COLUMN IF EXISTS fulfilment_route;
