-- What devices on the network may see. They have no logins, so everything
-- served to them must be read through these views.
CREATE VIEW shared_items AS
    SELECT * FROM visible_items WHERE library_id IN (SELECT id FROM libraries WHERE dlna_visible = 1);

CREATE VIEW shared_containers AS
    SELECT * FROM containers WHERE library_id IN (SELECT id FROM libraries WHERE dlna_visible = 1);

-- Goes up whenever anything that's shared changes, so that devices know to
-- look again.
INSERT INTO server_state (key, value) VALUES ('system_update_id', '1');
