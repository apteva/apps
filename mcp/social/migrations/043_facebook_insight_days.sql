-- Facebook stamps each Page Insights day with the moment it ends, so stored
-- days sat one day late. Move them back. Two steps, because a row's new time
-- is its neighbour's old one and the times are unique.
UPDATE social_metric_points
SET point_time = 'moved ' || strftime('%Y-%m-%dT%H:%M:%SZ', point_time, '-1 day')
WHERE platform = 'facebook' AND source = 'facebook_insights' AND period = 'day'
  AND strftime('%Y-%m-%dT%H:%M:%SZ', point_time, '-1 day') IS NOT NULL;
UPDATE social_metric_points
SET point_time = substr(point_time, 7)
WHERE platform = 'facebook' AND source = 'facebook_insights' AND period = 'day'
  AND point_time LIKE 'moved %';
