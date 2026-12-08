// db: a thin wrapper over pg.
const { Pool } = require("pg");
const pool = new Pool();
module.exports = { query: async (sql, params) => (await pool.query(sql, params)).rows };
