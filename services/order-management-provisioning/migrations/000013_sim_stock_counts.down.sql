-- Removes physical SIM stock counts (000013). Only the three count tables and
-- their trigger function go; sim_records and custody are not touched. DROP
-- does not fire the immutability triggers.
DROP TABLE IF EXISTS ordering.sim_stock_count_findings;
DROP TABLE IF EXISTS ordering.sim_stock_count_lines;
DROP TABLE IF EXISTS ordering.sim_stock_counts;
DROP FUNCTION IF EXISTS ordering.sim_stock_counts_immutable();
