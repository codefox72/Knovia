\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;

-- Required core tables. Keep collaboration snapshots and search vectors out
-- of the export. Only credentials used by the destination are selected.
SELECT jsonb_build_array('users', to_jsonb(u))
FROM (
    SELECT id, email, name, password, role, deactivated_at, deleted_at
    FROM public.users
) u;

SELECT jsonb_build_array('pages', to_jsonb(p) - 'ydoc' - 'tsv')
FROM public.pages p;

-- A few tables were introduced after the initial schema.
SELECT format(
    'SELECT jsonb_build_array(%L, %s) FROM public.%I r',
    name,
    CASE WHEN name IN ('workspaces', 'shares')
        THEN '''{}''::jsonb' ELSE 'to_jsonb(r)' END,
    name
)
FROM unnest(ARRAY[
    'workspaces', 'spaces', 'space_members', 'groups', 'group_users',
    'attachments', 'comments', 'page_history', 'shares', 'page_access',
    'page_permissions'
]) AS names(name)
WHERE to_regclass('public.' || name) IS NOT NULL
\gexec

SELECT 'SELECT jsonb_build_array(''user_mfa'', ''{}''::jsonb)
        FROM public.user_mfa r WHERE coalesce((to_jsonb(r)->>''is_enabled'')::boolean, false)'
WHERE to_regclass('public.user_mfa') IS NOT NULL
\gexec

ROLLBACK;
SELECT jsonb_build_array('_end', '{}'::jsonb);
