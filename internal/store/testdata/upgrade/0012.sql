UPDATE libraries SET online_pictures = 1 WHERE id = 1;
INSERT INTO online_questions (id, kind, key, artist, title, year, state, hash, error, attempts, asked_at, again_at) VALUES
    (81, 'series', 'ashow||0', '', 'A Show', 0, 'found', '00112233445566778899aabbccddeeff', '', 0, 1700001200, 9000000000),
    (82, 'film', 'betterfilm||0', '', 'Another Film', 0, 'refused', '', '', 0, 1700001201, 0);
INSERT INTO online_links (item_id, container_id, library_id, question_id) VALUES (NULL, 21, 1, 81);
