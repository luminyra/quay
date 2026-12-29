ALTER TABLE quay_resources DROP CONSTRAINT quay_resources_kind_check,
    ADD CONSTRAINT quay_resources_kind_check
    CHECK (kind IN ('provider', 'client_policy', 'cluster', 'route', 'site_set'));
