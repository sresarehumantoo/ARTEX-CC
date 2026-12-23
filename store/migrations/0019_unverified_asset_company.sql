-- insert_assets and import_engagement used to keep an asset's company_id in
-- extra without checking it, so it can name a company that did not exist yet,
-- or one of the exporting server. Nothing stored tells which, so it is kept
-- only as unverified_company_id, and dropped where the asset has a company.
UPDATE assets
   SET extra = CASE WHEN company_id IS NULL
                    THEN (extra - 'company_id') || jsonb_build_object('unverified_company_id', extra->'company_id')
                    ELSE extra - 'company_id' END
 WHERE extra->'company_id' IS NOT NULL;
