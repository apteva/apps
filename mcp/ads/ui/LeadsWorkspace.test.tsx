import { expect, test } from "bun:test";
import { leadCampaignLabel, leadStatusLabel } from "./LeadsWorkspace";

test("lead status labels cover every stored status", () => {
  expect(leadStatusLabel.new).toBe("Stored");
  expect(leadStatusLabel.synced).toBe("In CRM");
  expect(leadStatusLabel.sync_failed).toBe("CRM retry");
});

test("campaign label falls back to the id, then a dash", () => {
  expect(leadCampaignLabel({ campaign_name: "Search leads", campaign_id: "55" })).toBe("Search leads");
  expect(leadCampaignLabel({ campaign_id: "55" })).toBe("55");
  expect(leadCampaignLabel({})).toBe("—");
});
