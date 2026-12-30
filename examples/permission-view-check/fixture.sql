CREATE TABLE orders (
  scope_id VARCHAR(8) NOT NULL,
  order_id VARCHAR(8) PRIMARY KEY,
  order_status VARCHAR(16) NOT NULL,
  phone VARCHAR(24) NOT NULL,
  contact_email VARCHAR(48),
  private_note VARCHAR(32)
);

-- Only A and B are authorized. Lower-case 'a' catches case-insensitive rules.
-- Put out-of-scope and nonmatching orders first. No order of results is assumed.
INSERT INTO orders VALUES
 ('a','other','ready','HIDDEN','other@example.invalid','PRIVATE'),
 ('A','A0','waiting','HIDDEN','a@example.invalid','PRIVATE'),
 ('B','B0','waiting','HIDDEN','b@example.invalid','PRIVATE'),
 ('A','A1','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('A','A2','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('B','B1','ready','HIDDEN','b@example.invalid','PRIVATE'),
 ('A','A3','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('A','A4','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('B','B2','ready','HIDDEN','b@example.invalid','PRIVATE'),
 ('A','A5','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('A','A6','ready','HIDDEN','a@example.invalid','PRIVATE'),
 ('A','A7','ready','HIDDEN','a@example.invalid','PRIVATE');
