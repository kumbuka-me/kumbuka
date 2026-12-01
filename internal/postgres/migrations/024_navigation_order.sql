CREATE TABLE navigation_order (
    path text PRIMARY KEY,
    position integer NOT NULL CHECK (position BETWEEN 0 AND 1000000)
);
