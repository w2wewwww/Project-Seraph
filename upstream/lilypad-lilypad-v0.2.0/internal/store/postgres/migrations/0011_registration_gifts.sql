CREATE TABLE registration_gift_grants (
    user_id BIGINT NOT NULL REFERENCES accounts(user_id) ON DELETE CASCADE,
    gift_key TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, gift_key)
);
