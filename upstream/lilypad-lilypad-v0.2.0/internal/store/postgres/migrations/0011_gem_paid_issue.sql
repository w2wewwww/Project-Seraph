-- Simulated pack purchases credit paid (有償) gems through the wallet
-- settlement path. The original check only allowed free-only issue rows;
-- allow a paid-only issue row alongside them.
ALTER TABLE gem_transactions DROP CONSTRAINT gem_transactions_check;
ALTER TABLE gem_transactions ADD CONSTRAINT gem_transactions_check CHECK (
    (transaction_type = 1 AND free_delta <= 0 AND paid_delta <= 0
        AND (free_delta < 0 OR paid_delta < 0))
    OR (transaction_type = 3 AND free_delta > 0 AND paid_delta = 0)
    OR (transaction_type = 3 AND free_delta = 0 AND paid_delta > 0)
);
