CREATE TABLE paper_risk_reports (
 project TEXT NOT NULL, portfolio_id INTEGER NOT NULL REFERENCES portfolios(id) ON DELETE CASCADE,
 owner INTEGER NOT NULL, id TEXT NOT NULL, report TEXT NOT NULL,
 PRIMARY KEY(project,portfolio_id,owner,id)
);
