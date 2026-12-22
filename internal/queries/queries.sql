-- name: GetSchemas :many
SELECT
    pg_namespace.nspname::TEXT AS schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    COALESCE(
        pg_catalog.obj_description(pg_namespace.oid, 'pg_namespace'), ''
    )::TEXT AS description
FROM pg_catalog.pg_namespace
INNER JOIN pg_catalog.pg_roles AS owner_role
    ON pg_namespace.nspowner = owner_role.oid
WHERE
    pg_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND pg_namespace.nspname !~ '^pg_toast'
    AND pg_namespace.nspname !~ '^pg_temp'
    -- Exclude schemas owned by extensions
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_namespace'::REGCLASS
            AND depend.objid = pg_namespace.oid
            AND depend.deptype = 'e'
    );

-- name: GetCurrentUser :one
SELECT current_user::TEXT;

-- name: GetServerVersionNum :one
SELECT CURRENT_SETTING('server_version_num')::INT;

-- name: GetSchemaPrivileges :many
WITH parsed_acl AS (
    SELECT
        n.nspname AS schema_name,
        n.nspowner AS owner_oid,
        (ACLEXPLODE(n.nspacl)).grantee AS grantee_oid,
        (ACLEXPLODE(n.nspacl)).privilege_type AS privilege_type,
        (ACLEXPLODE(n.nspacl)).is_grantable AS is_grantable
    FROM pg_catalog.pg_namespace AS n
    WHERE
        n.nspname NOT IN ('pg_catalog', 'information_schema')
        AND n.nspname !~ '^pg_toast'
        AND n.nspname !~ '^pg_temp'
        -- Exclude schemas owned by extensions
        AND NOT EXISTS (
            SELECT depend.objid
            FROM pg_catalog.pg_depend AS depend
            WHERE
                depend.classid = 'pg_namespace'::REGCLASS
                AND depend.objid = n.oid
                AND depend.deptype = 'e'
        )
)

SELECT
    pa.schema_name::TEXT AS schema_name,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    pa.privilege_type::TEXT AS privilege,
    pa.is_grantable
FROM parsed_acl AS pa
LEFT JOIN pg_catalog.pg_roles AS grantee_role
    ON pa.grantee_oid = grantee_role.oid
-- Exclude privileges granted to the schema owner (these are implicit)
WHERE pa.grantee_oid != pa.owner_oid OR pa.grantee_oid = 0
ORDER BY pa.schema_name, grantee, pa.privilege_type;

-- name: GetDefaultPrivileges :many
-- Returns one row per (default privilege rule,
-- grantee, privilege) triple, i.e. one aclitem of one schema-scoped
-- `pg_default_acl` row. Only rules scoped to a schema (`ALTER DEFAULT
-- PRIVILEGES ... IN SCHEMA ...`, defaclnamespace != 0) are returned: a
-- database-wide rule is not attached to any schema, so it cannot be expressed
-- by a schema-scoped declarative source and would show up as spurious drift
-- against a temporary database. Privileges granted to the rule's own target
-- role are excluded: Postgres materializes the object owner's implicit grants
-- into defaclacl as soon as any explicit grant is added.
WITH parsed_acl AS (
    SELECT
        defacl.defaclrole AS target_role_oid,
        defacl.defaclnamespace AS schema_oid,
        defacl.defaclobjtype AS object_type,
        (ACLEXPLODE(defacl.defaclacl)).grantee AS grantee_oid,
        (ACLEXPLODE(defacl.defaclacl)).privilege_type AS privilege_type,
        (ACLEXPLODE(defacl.defaclacl)).is_grantable AS is_grantable
    FROM pg_catalog.pg_default_acl AS defacl
)

SELECT
    target_role.rolname::TEXT AS target_role,
    schema_namespace.nspname::TEXT AS schema_name,
    pa.object_type::TEXT AS object_type,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    pa.privilege_type::TEXT AS privilege,
    pa.is_grantable
FROM parsed_acl AS pa
INNER JOIN
    pg_catalog.pg_namespace AS schema_namespace
    ON pa.schema_oid = schema_namespace.oid
INNER JOIN
    pg_catalog.pg_roles AS target_role
    ON pa.target_role_oid = target_role.oid
LEFT JOIN
    pg_catalog.pg_roles AS grantee_role
    ON pa.grantee_oid = grantee_role.oid
WHERE
    pa.grantee_oid != pa.target_role_oid
    AND schema_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND schema_namespace.nspname !~ '^pg_toast'
    AND schema_namespace.nspname !~ '^pg_temp'
ORDER BY target_role, schema_name, object_type, grantee, privilege;

-- name: GetTables :many
SELECT
    c.oid,
    c.relname::TEXT AS table_name,
    table_namespace.nspname::TEXT AS table_schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    c.relreplident::TEXT AS replica_identity,
    c.relrowsecurity AS rls_enabled,
    c.relforcerowsecurity AS rls_forced,
    c.reloptions::TEXT [] AS rel_options,
    COALESCE(parent_c.relname, '')::TEXT AS parent_table_name,
    COALESCE(parent_namespace.nspname, '')::TEXT AS parent_table_schema_name,
    (CASE
        WHEN c.relkind = 'p' THEN pg_catalog.pg_get_partkeydef(c.oid)
        ELSE ''
    END)::TEXT
    AS partition_key_def,
    (CASE
        WHEN c.relispartition THEN pg_catalog.pg_get_expr(c.relpartbound, c.oid)
        ELSE ''
    END)::TEXT AS partition_for_values,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    c.relpersistence = 'u' AS is_unlogged
FROM pg_catalog.pg_class AS c
INNER JOIN
    pg_catalog.pg_namespace AS table_namespace
    ON c.relnamespace = table_namespace.oid
INNER JOIN pg_catalog.pg_roles AS owner_role ON c.relowner = owner_role.oid
LEFT JOIN
    pg_catalog.pg_inherits AS table_inherits
    ON c.oid = table_inherits.inhrelid
LEFT JOIN
    pg_catalog.pg_class AS parent_c
    ON table_inherits.inhparent = parent_c.oid
LEFT JOIN
    pg_catalog.pg_namespace AS parent_namespace
    ON parent_c.relnamespace = parent_namespace.oid
WHERE
    table_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND table_namespace.nspname !~ '^pg_toast'
    AND table_namespace.nspname !~ '^pg_temp'
    AND (c.relkind = 'r' OR c.relkind = 'p')
    -- Exclude tables owned by extensions
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = c.oid
            AND depend.deptype = 'e'
    );

-- name: GetColumnsForTable :many
WITH identity_col_seq AS (
    SELECT
        depend.refobjid AS owner_relid,
        depend.refobjsubid AS owner_attnum,
        pg_seq.seqstart,
        pg_seq.seqincrement,
        pg_seq.seqmax,
        pg_seq.seqmin,
        pg_seq.seqcache,
        pg_seq.seqcycle
    FROM pg_catalog.pg_sequence AS pg_seq
    INNER JOIN pg_catalog.pg_depend AS depend
        ON
            depend.classid = 'pg_class'::REGCLASS
            AND pg_seq.seqrelid = depend.objid
            AND depend.refclassid = 'pg_class'::REGCLASS
            AND depend.deptype = 'i'
    INNER JOIN pg_catalog.pg_attribute AS owner_attr
        ON
            depend.refobjid = owner_attr.attrelid
            AND depend.refobjsubid = owner_attr.attnum
    WHERE owner_attr.attidentity != ''
)

SELECT
    a.attname::TEXT AS column_name,
    a.attnotnull AS is_not_null,
    a.atthasmissing AS has_missing_val_optimization,
    a.attlen AS column_size,
    a.attidentity::TEXT AS identity_type,
    identity_col_seq.seqstart AS start_value,
    identity_col_seq.seqincrement AS increment_value,
    identity_col_seq.seqmax AS max_value,
    identity_col_seq.seqmin AS min_value,
    identity_col_seq.seqcache AS cache_size,
    identity_col_seq.seqcycle AS is_cycle,
    COALESCE(coll.collname, '')::TEXT AS collation_name,
    COALESCE(collation_namespace.nspname, '')::TEXT AS collation_schema_name,
    COALESCE(
        CASE
            WHEN a.attgenerated != '' THEN ''
            ELSE pg_catalog.pg_get_expr(d.adbin, d.adrelid)
        END, ''
    )::TEXT AS default_value,
    COALESCE(
        CASE
            WHEN a.attgenerated != ''
                THEN pg_catalog.pg_get_expr(d.adbin, d.adrelid)
            ELSE ''
        END, ''
    )::TEXT AS generation_expression,
    -- Empty for an ordinary column, 's' for stored and 'v' for virtual
    -- generated columns (PostgreSQL 18+).
    a.attgenerated::TEXT AS generation_type,
    COALESCE(
        pg_catalog.col_description(a.attrelid, a.attnum), ''
    )::TEXT AS description,
    ARRAY(
        SELECT
            JSONB_BUILD_OBJECT(
                'schema', proc_namespace.nspname,
                'name', proc_relation.proname,
                'identity_arguments',
                pg_catalog.pg_get_function_identity_arguments(proc_relation.oid)
            )::TEXT
        FROM pg_catalog.pg_depend AS depend
        INNER JOIN
            pg_catalog.pg_proc AS proc_relation
            ON
                depend.refclassid = 'pg_proc'::REGCLASS
                AND depend.refobjid = proc_relation.oid
        INNER JOIN
            pg_catalog.pg_namespace AS proc_namespace
            ON proc_relation.pronamespace = proc_namespace.oid
        WHERE
            (
                depend.classid = 'pg_attrdef'::REGCLASS
                AND depend.objid = d.oid
                AND depend.deptype = 'n'
            )
            OR (
                depend.classid = 'pg_class'::REGCLASS
                AND depend.objid = a.attrelid
                AND depend.objsubid = a.attnum
            )
    )::TEXT [] AS default_depends_on_functions,
    -- The functions the column's default or generation expression calls, as
    -- JSON objects of schema, name and identity arguments. PostgreSQL 14
    -- records the calls of a generation expression as automatic
    -- dependencies of the column itself, so dropping such a function
    -- silently drops the column; later versions record them on its
    -- pg_attrdef row and refuse the drop, as every version does for a
    -- default. Both are read.
    ARRAY(
        SELECT ref_attr.attname::TEXT
        FROM pg_catalog.pg_attribute AS ref_attr
        WHERE
            a.attgenerated != ''
            AND ref_attr.attrelid = a.attrelid
            AND ref_attr.attnum > 0
            AND ref_attr.attnum != a.attnum
            AND EXISTS (
                SELECT 1
                FROM pg_catalog.pg_depend AS depend
                WHERE
                    depend.refclassid = 'pg_class'::REGCLASS
                    AND depend.refobjid = ref_attr.attrelid
                    AND depend.refobjsubid = ref_attr.attnum
                    AND (
                        (
                            depend.classid = 'pg_attrdef'::REGCLASS
                            AND depend.objid = d.oid
                        )
                        OR (
                            depend.classid = 'pg_class'::REGCLASS
                            AND depend.objid = a.attrelid
                            AND depend.objsubid = a.attnum
                        )
                    )
            )
        ORDER BY ref_attr.attnum
    )::TEXT [] AS generation_depends_on_columns,
    -- The other columns of the table a generated column's expression reads,
    -- in their physical order; empty for an ordinary column. Where PostgreSQL
    -- records the reads depends on its version (14: dependencies of the column
    -- itself; 18: dependencies of its pg_attrdef row), so both are read.
    pg_catalog.format_type(a.atttypid, a.atttypmod) AS column_type
FROM pg_catalog.pg_attribute AS a
LEFT JOIN
    pg_catalog.pg_attrdef AS d
    ON (a.attrelid = d.adrelid AND a.attnum = d.adnum)
LEFT JOIN pg_catalog.pg_collation AS coll ON a.attcollation = coll.oid
LEFT JOIN
    pg_catalog.pg_namespace AS collation_namespace
    ON coll.collnamespace = collation_namespace.oid
LEFT JOIN
    identity_col_seq
    ON
        a.attrelid = identity_col_seq.owner_relid
        AND a.attnum = identity_col_seq.owner_attnum
WHERE
    a.attrelid = $1
    AND a.attnum > 0
    AND NOT a.attisdropped
ORDER BY a.attnum;

-- name: GetIndexes :many
SELECT
    c.oid,
    c.relname::TEXT AS index_name,
    table_c.relname::TEXT AS table_name,
    table_namespace.nspname::TEXT AS table_schema_name,
    table_c.relkind::TEXT AS owning_table_relkind,
    pg_catalog.pg_get_indexdef(c.oid)::TEXT AS def_stmt,
    COALESCE(con.conname, '')::TEXT AS constraint_name,
    COALESCE(con.contype, '')::TEXT AS constraint_type,
    COALESCE(
        pg_catalog.pg_get_constraintdef(con.oid), ''
    )::TEXT AS constraint_def,
    i.indisvalid AS index_is_valid,
    i.indisprimary AS index_is_pk,
    i.indisunique AS index_is_unique,
    COALESCE(parent_c.relname, '')::TEXT AS parent_index_name,
    COALESCE(parent_namespace.nspname, '')::TEXT AS parent_index_schema_name,
    -- The columns the index reads: its key and included columns, and those only
    -- its expressions or its predicate name. PostgreSQL records the latter in
    -- pg_depend, except for a reference to the whole row, which it stores as
    -- column number 0 and which reads every column.
    ARRAY(
        SELECT att.attname
        FROM pg_catalog.pg_attribute AS att
        WHERE
            att.attrelid = i.indrelid
            AND att.attnum > 0
            AND NOT att.attisdropped
            AND (
                att.attnum IN (
                    SELECT indkey.attnum
                    FROM UNNEST(i.indkey) AS indkey (attnum)
                    UNION ALL
                    SELECT depend.refobjsubid
                    FROM pg_catalog.pg_depend AS depend
                    WHERE
                        depend.classid = 'pg_class'::REGCLASS
                        AND depend.objid = c.oid
                        AND depend.refclassid = 'pg_class'::REGCLASS
                        AND depend.refobjid = i.indrelid
                )
                OR CONCAT(i.indexprs, i.indpred) ~ ':varattno 0 '
            )
        ORDER BY att.attname
    )::TEXT [] AS column_names,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    COALESCE(
        pg_catalog.obj_description(con.oid, 'pg_constraint'), ''
    )::TEXT AS constraint_description,
    ARRAY(
        SELECT
            JSONB_BUILD_OBJECT(
                'schema', proc_namespace.nspname,
                'name', proc_relation.proname,
                'identity_arguments',
                pg_catalog.pg_get_function_identity_arguments(proc_relation.oid)
            )::TEXT
        FROM pg_catalog.pg_depend AS depend
        INNER JOIN
            pg_catalog.pg_proc AS proc_relation
            ON
                depend.refclassid = 'pg_proc'::REGCLASS
                AND depend.refobjid = proc_relation.oid
        INNER JOIN
            pg_catalog.pg_namespace AS proc_namespace
            ON proc_relation.pronamespace = proc_namespace.oid
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = c.oid
            AND depend.deptype = 'n'
    )::TEXT [] AS depends_on_functions,
    -- The functions the index's expressions or predicate call, as JSON objects
    -- of schema, name and identity arguments. PostgreSQL refuses to drop such a
    -- function while the index exists.
    COALESCE(con.conislocal, false) AS constraint_is_local
FROM pg_catalog.pg_class AS c
INNER JOIN pg_catalog.pg_index AS i ON (c.oid = i.indexrelid)
INNER JOIN pg_catalog.pg_class AS table_c ON (i.indrelid = table_c.oid)
INNER JOIN pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
LEFT JOIN
    pg_catalog.pg_constraint AS con
    ON (c.oid = con.conindid AND con.contype IN ('p', 'u', null))
LEFT JOIN
    pg_catalog.pg_inherits AS idx_inherits
    ON (c.oid = idx_inherits.inhrelid)
LEFT JOIN
    pg_catalog.pg_class AS parent_c
    ON (idx_inherits.inhparent = parent_c.oid)
LEFT JOIN
    pg_catalog.pg_namespace AS parent_namespace
    ON parent_c.relnamespace = parent_namespace.oid
WHERE
    table_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND table_namespace.nspname !~ '^pg_toast'
    AND table_namespace.nspname !~ '^pg_temp'
    AND (c.relkind = 'i' OR c.relkind = 'I')
    -- Exclude indexes of tables's  extensions
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = table_c.oid
            AND depend.deptype = 'e'
    );

-- name: GetCheckConstraints :many
SELECT
    pg_constraint.oid,
    pg_constraint.conname::TEXT AS constraint_name,
    (
        SELECT ARRAY_AGG(a.attname)
        FROM UNNEST(pg_constraint.conkey) AS conkey
        INNER JOIN pg_catalog.pg_attribute AS a ON conkey = a.attnum
        WHERE
            a.attrelid = pg_constraint.conrelid
            AND a.attnum = ANY(pg_constraint.conkey)
            AND NOT a.attisdropped
    )::TEXT [] AS column_names,
    pg_class.relname::TEXT AS table_name,
    table_namespace.nspname::TEXT AS table_schema_name,
    pg_constraint.convalidated AS is_valid,
    pg_constraint.connoinherit AS is_not_inheritable,
    COALESCE(
        pg_catalog.obj_description(pg_constraint.oid, 'pg_constraint'), ''
    )::TEXT AS description,
    pg_catalog.pg_get_expr(
        pg_constraint.conbin, pg_constraint.conrelid
    ) AS constraint_expression
FROM pg_catalog.pg_constraint
INNER JOIN pg_catalog.pg_class ON pg_constraint.conrelid = pg_class.oid
INNER JOIN
    pg_catalog.pg_namespace AS table_namespace
    ON pg_class.relnamespace = table_namespace.oid
WHERE
    table_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND table_namespace.nspname !~ '^pg_toast'
    AND table_namespace.nspname !~ '^pg_temp'
    AND pg_constraint.contype = 'c'
    AND pg_constraint.conislocal;

-- name: GetForeignKeyConstraints :many
SELECT
    pg_constraint.conname::TEXT AS constraint_name,
    constraint_c.relname::TEXT AS owning_table_name,
    constraint_namespace.nspname::TEXT AS owning_table_schema_name,
    foreign_table_c.relname::TEXT AS foreign_table_name,
    foreign_table_namespace.nspname::TEXT AS foreign_table_schema_name,
    pg_constraint.convalidated AS is_valid,
    COALESCE(
        pg_catalog.obj_description(pg_constraint.oid, 'pg_constraint'), ''
    )::TEXT AS description,
    pg_catalog.pg_get_constraintdef(pg_constraint.oid) AS constraint_def
FROM pg_catalog.pg_constraint
INNER JOIN
    pg_catalog.pg_class AS constraint_c
    ON pg_constraint.conrelid = constraint_c.oid
INNER JOIN pg_catalog.pg_namespace AS constraint_namespace
    ON pg_constraint.connamespace = constraint_namespace.oid
INNER JOIN
    pg_catalog.pg_class AS foreign_table_c
    ON pg_constraint.confrelid = foreign_table_c.oid
INNER JOIN pg_catalog.pg_namespace AS foreign_table_namespace
    ON
        foreign_table_c.relnamespace = foreign_table_namespace.oid
WHERE
    constraint_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND constraint_namespace.nspname !~ '^pg_toast'
    AND constraint_namespace.nspname !~ '^pg_temp'
    AND pg_constraint.contype = 'f'
    AND pg_constraint.conislocal;

-- name: GetProcs :many
SELECT
    pg_proc.oid,
    pg_proc.proname::TEXT AS func_name,
    proc_namespace.nspname::TEXT AS func_schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    proc_lang.lanname::TEXT AS func_lang,
    -- Only trailing input parameters can have defaults, so a smaller count
    -- means a parameter lost its default, which a `CREATE OR REPLACE` refuses
    -- (42P13).
    pg_proc.pronargdefaults AS func_parameter_default_count,
    COALESCE(
        pg_catalog.pg_get_function_result(pg_proc.oid), ''
    )::TEXT AS func_result,
    -- The result type is what a `CREATE OR REPLACE` cannot change: PostgreSQL
    -- raises SQLSTATE 42P13 when the RETURNS clause differs for the same
    -- identity arguments, so the diff needs it to decide between replacing and
    -- recreating a function.
    COALESCE(
        pg_catalog.obj_description(pg_proc.oid, 'pg_proc'), ''
    )::TEXT AS description,
    ARRAY(
        SELECT
            JSON_BUILD_OBJECT(
                'grantee', COALESCE(role_r.rolname, ''),
                'privilege', acl.privilege_type,
                'is_grantable', acl.is_grantable
            )::TEXT
        FROM
            ACLEXPLODE(
                COALESCE(pg_proc.proacl, ACLDEFAULT('f', pg_proc.proowner))
            ) AS acl
        LEFT JOIN pg_catalog.pg_roles AS role_r
            ON acl.grantee = role_r.oid
        WHERE acl.grantee != pg_proc.proowner OR acl.grantee = 0
        -- sqlfluff's RF01 cannot resolve an alias of a table function.
        ORDER BY COALESCE(role_r.rolname, ''), acl.privilege_type -- noqa: RF01
    )::TEXT [] AS privileges, -- noqa: RF04
    pg_catalog.pg_get_function_identity_arguments(
        pg_proc.oid
    ) AS func_identity_arguments,
    pg_catalog.pg_get_functiondef(pg_proc.oid) AS func_def
FROM pg_catalog.pg_proc
INNER JOIN
    pg_catalog.pg_namespace AS proc_namespace
    ON pg_proc.pronamespace = proc_namespace.oid
INNER JOIN
    pg_catalog.pg_roles AS owner_role
    ON pg_proc.proowner = owner_role.oid
INNER JOIN
    pg_catalog.pg_language AS proc_lang
    ON pg_proc.prolang = proc_lang.oid
WHERE
    proc_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND proc_namespace.nspname !~ '^pg_toast'
    AND proc_namespace.nspname !~ '^pg_temp'
    AND pg_proc.prokind = $1
    -- Exclude functions belonging to extensions
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_proc'::REGCLASS
            AND depend.objid = pg_proc.oid
            AND depend.deptype = 'e'
    );

-- name: GetDependsOnCompositeTypes :many
-- Returns the composite types (typtype = 'c') that the given object depends on.
-- This includes dependencies through PostgreSQL's automatically-created array
-- type for a composite type, e.g. `some_type[]`.
-- For a relation (`pg_class`) it also returns the types its check and other
-- constraints, column defaults and generation expressions, indexes, policies
-- and triggers depend on: a plan creates these with the relation or after it,
-- so the relation waits for every type they name.
-- Used to drive cascading drop+recreate of functions and procedures when the
-- attribute list of a composite type changes, and to order a composite type
-- before the tables and routines that use it.
WITH dependent_object AS (
    SELECT
        sqlc.arg(system_catalog)::REGCLASS AS classid,
        sqlc.arg(object_id)::OID AS objid
    UNION ALL
    SELECT
        'pg_constraint'::REGCLASS AS classid,
        pg_constraint.oid AS objid
    FROM pg_catalog.pg_constraint AS pg_constraint
    WHERE
        sqlc.arg(system_catalog)::REGCLASS = 'pg_class'::REGCLASS
        AND pg_constraint.conrelid = sqlc.arg(object_id)::OID
    UNION ALL
    SELECT
        'pg_attrdef'::REGCLASS AS classid,
        pg_attrdef.oid AS objid
    FROM pg_catalog.pg_attrdef AS pg_attrdef
    WHERE
        sqlc.arg(system_catalog)::REGCLASS = 'pg_class'::REGCLASS
        AND pg_attrdef.adrelid = sqlc.arg(object_id)::OID
    UNION ALL
    SELECT
        'pg_class'::REGCLASS AS classid,
        pg_index.indexrelid AS objid
    FROM pg_catalog.pg_index AS pg_index
    WHERE
        sqlc.arg(system_catalog)::REGCLASS = 'pg_class'::REGCLASS
        AND pg_index.indrelid = sqlc.arg(object_id)::OID
    UNION ALL
    SELECT
        'pg_policy'::REGCLASS AS classid,
        pg_policy.oid AS objid
    FROM pg_catalog.pg_policy AS pg_policy
    WHERE
        sqlc.arg(system_catalog)::REGCLASS = 'pg_class'::REGCLASS
        AND pg_policy.polrelid = sqlc.arg(object_id)::OID
    UNION ALL
    SELECT
        'pg_trigger'::REGCLASS AS classid,
        pg_trigger.oid AS objid
    FROM pg_catalog.pg_trigger AS pg_trigger
    WHERE
        sqlc.arg(system_catalog)::REGCLASS = 'pg_class'::REGCLASS
        AND pg_trigger.tgrelid = sqlc.arg(object_id)::OID
)

SELECT DISTINCT
    pg_type.typname::TEXT AS type_name,
    type_namespace.nspname::TEXT AS type_schema_name
FROM dependent_object
INNER JOIN pg_catalog.pg_depend AS depend
    ON
        dependent_object.classid = depend.classid
        AND dependent_object.objid = depend.objid
INNER JOIN pg_catalog.pg_type AS referenced_type
    ON
        depend.refclassid = 'pg_type'::REGCLASS
        AND depend.refobjid = referenced_type.oid
INNER JOIN pg_catalog.pg_type AS pg_type
    ON
        (
            referenced_type.oid = pg_type.oid
            OR referenced_type.typelem = pg_type.oid
        )
        AND pg_type.typtype = 'c'
INNER JOIN
    pg_catalog.pg_namespace AS type_namespace
    ON pg_type.typnamespace = type_namespace.oid
INNER JOIN pg_catalog.pg_class AS rel
    ON pg_type.typrelid = rel.oid AND rel.relkind = 'c'
WHERE depend.deptype = 'n';

-- name: GetCompositeTypeTableConsumers :many
-- Returns the tables (relkind in r,p) whose columns are typed by the given
-- composite type. Used to refuse a `CREATE TYPE` attribute change when a
-- table column depends on the type — recreating the type would require
-- rewriting the table, which is out of scope for this generator.
SELECT
    consumer_c.relname::TEXT AS table_name,
    consumer_ns.nspname::TEXT AS table_schema_name
FROM pg_catalog.pg_attribute AS att
INNER JOIN pg_catalog.pg_class AS consumer_c
    ON
        att.attrelid = consumer_c.oid
        AND consumer_c.relkind IN ('r', 'p')
INNER JOIN pg_catalog.pg_namespace AS consumer_ns
    ON consumer_c.relnamespace = consumer_ns.oid
WHERE
    (
        att.atttypid = sqlc.arg(type_oid)
        OR att.atttypid = (
            SELECT pg_type.typarray
            FROM pg_catalog.pg_type
            WHERE pg_type.oid = sqlc.arg(type_oid)
        )
    )
    AND att.attnum > 0
    AND NOT att.attisdropped;

-- name: GetDependsOnFunctions :many
SELECT
    pg_proc.proname::TEXT AS func_name,
    proc_namespace.nspname::TEXT AS func_schema_name,
    pg_catalog.pg_get_function_identity_arguments(
        pg_proc.oid
    ) AS func_identity_arguments
FROM pg_catalog.pg_depend AS depend
INNER JOIN pg_catalog.pg_proc AS pg_proc
    ON
        depend.refclassid = 'pg_proc'::REGCLASS
        AND depend.refobjid = pg_proc.oid
INNER JOIN
    pg_catalog.pg_namespace AS proc_namespace
    ON pg_proc.pronamespace = proc_namespace.oid
WHERE
    depend.classid = sqlc.arg(system_catalog)::REGCLASS
    AND depend.objid = sqlc.arg(object_id)
    AND depend.deptype = 'n';

-- name: GetTriggers :many
SELECT
    trig.tgname::TEXT AS trigger_name,
    owning_c.relname::TEXT AS owning_table_name,
    owning_c_namespace.nspname::TEXT AS owning_table_schema_name,
    pg_proc.proname::TEXT AS func_name,
    proc_namespace.nspname::TEXT AS func_schema_name,
    COALESCE(
        pg_catalog.obj_description(trig.oid, 'pg_trigger'), ''
    )::TEXT AS description,
    trig.tgenabled::TEXT AS enabled,
    ARRAY(
        SELECT
            JSONB_BUILD_OBJECT(
                'schema', dep_proc_namespace.nspname,
                'name', dep_proc.proname,
                'identity_arguments',
                pg_catalog.pg_get_function_identity_arguments(dep_proc.oid)
            )::TEXT
        FROM pg_catalog.pg_depend AS depend
        INNER JOIN
            pg_catalog.pg_proc AS dep_proc
            ON
                depend.refclassid = 'pg_proc'::REGCLASS
                AND depend.refobjid = dep_proc.oid
        INNER JOIN
            pg_catalog.pg_namespace AS dep_proc_namespace
            ON dep_proc.pronamespace = dep_proc_namespace.oid
        WHERE
            depend.classid = 'pg_trigger'::REGCLASS
            AND depend.objid = trig.oid
            AND depend.deptype = 'n'
    )::TEXT [] AS depends_on_functions,
    pg_catalog.pg_get_function_identity_arguments(
        pg_proc.oid
    ) AS func_identity_arguments,
    -- O (enabled), D (disabled), R (replica only) or A (always).
    pg_catalog.pg_get_triggerdef(trig.oid) AS trigger_def,
    -- The functions the trigger calls, its own function and those its WHEN
    -- condition calls, as JSON objects of schema, name and identity arguments.
    trig.tgconstraint != 0 AS is_constraint
FROM pg_catalog.pg_trigger AS trig
INNER JOIN pg_catalog.pg_class AS owning_c ON trig.tgrelid = owning_c.oid
INNER JOIN
    pg_catalog.pg_namespace AS owning_c_namespace
    ON owning_c.relnamespace = owning_c_namespace.oid
INNER JOIN pg_catalog.pg_proc AS pg_proc ON trig.tgfoid = pg_proc.oid
INNER JOIN
    pg_catalog.pg_namespace AS proc_namespace
    ON pg_proc.pronamespace = proc_namespace.oid
WHERE
    owning_c_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND owning_c_namespace.nspname !~ '^pg_toast'
    AND owning_c_namespace.nspname !~ '^pg_temp'
    AND trig.tgparentid = 0
    AND NOT trig.tgisinternal;

-- name: GetSequences :many
SELECT
    seq_c.relname::TEXT AS sequence_name,
    seq_ns.nspname::TEXT AS sequence_schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    COALESCE(owner_attr.attname, '')::TEXT AS owner_column_name,
    COALESCE(owner_ns.nspname, '')::TEXT AS owner_schema_name,
    COALESCE(owner_c.relname, '')::TEXT AS owner_table_name,
    COALESCE(depend.deptype, '')::TEXT AS dependency_type,
    ARRAY(
        SELECT
            JSON_BUILD_OBJECT(
                'grantee', COALESCE(role_r.rolname, ''),
                'privilege', acl.privilege_type,
                'is_grantable', acl.is_grantable
            )::TEXT
        FROM
            ACLEXPLODE(
                COALESCE(seq_c.relacl, ACLDEFAULT('s', seq_c.relowner))
            ) AS acl
        LEFT JOIN pg_catalog.pg_roles AS role_r
            ON acl.grantee = role_r.oid
        WHERE acl.grantee != seq_c.relowner OR acl.grantee = 0
        -- sqlfluff's RF01 cannot resolve an alias of a table function.
        ORDER BY COALESCE(role_r.rolname, ''), acl.privilege_type -- noqa: RF01
    )::TEXT [] AS privileges, -- noqa: RF04
    pg_seq.seqstart AS start_value,
    pg_seq.seqincrement AS increment_value,
    pg_seq.seqmax AS max_value,
    pg_seq.seqmin AS min_value,
    pg_seq.seqcache AS cache_size,
    pg_seq.seqcycle AS is_cycle,
    COALESCE(
        pg_catalog.obj_description(pg_seq.seqrelid, 'pg_class'), ''
    )::TEXT AS description,
    FORMAT_TYPE(pg_seq.seqtypid, null) AS data_type
FROM pg_catalog.pg_sequence AS pg_seq
INNER JOIN pg_catalog.pg_class AS seq_c ON pg_seq.seqrelid = seq_c.oid
INNER JOIN pg_catalog.pg_namespace AS seq_ns ON seq_c.relnamespace = seq_ns.oid
INNER JOIN pg_catalog.pg_roles AS owner_role ON seq_c.relowner = owner_role.oid
LEFT JOIN pg_catalog.pg_depend AS depend
    ON
        depend.classid = 'pg_class'::REGCLASS
        AND pg_seq.seqrelid = depend.objid
        AND depend.refclassid = 'pg_class'::REGCLASS
        AND depend.deptype IN ('a', 'i')
LEFT JOIN pg_catalog.pg_attribute AS owner_attr
    ON
        depend.refobjid = owner_attr.attrelid
        AND depend.refobjsubid = owner_attr.attnum
LEFT JOIN pg_catalog.pg_class AS owner_c ON depend.refobjid = owner_c.oid
LEFT JOIN
    pg_catalog.pg_namespace AS owner_ns
    ON owner_c.relnamespace = owner_ns.oid
WHERE
    seq_ns.nspname NOT IN ('pg_catalog', 'information_schema')
    AND seq_ns.nspname !~ '^pg_toast'
    AND seq_ns.nspname !~ '^pg_temp'
    -- Identity-owned sequences are included: they are created and dropped with
    -- their identity column, and the sequence generator plans only their
    -- privileges (dependency_type = 'i').
    -- Exclude sequences belonging to extensions
    AND NOT EXISTS (
        SELECT ext_depend.objid
        FROM pg_catalog.pg_depend AS ext_depend
        WHERE
            ext_depend.classid = 'pg_class'::REGCLASS
            AND ext_depend.objid = pg_seq.seqrelid
            AND ext_depend.deptype = 'e'
    );

-- name: GetDependsOnDomains :many
-- Returns the domains (typtype = 'd') that the given object depends on. This
-- includes dependencies through PostgreSQL's automatically-created array type
-- for a domain, e.g. `some_domain[]`.
-- Used to order a domain's CREATE before every consumer that is typed with it
-- (table columns, function/procedure signatures, other domains).
SELECT DISTINCT
    pg_type.typname::TEXT AS domain_name,
    type_namespace.nspname::TEXT AS domain_schema_name
FROM pg_catalog.pg_depend AS depend
INNER JOIN pg_catalog.pg_type AS referenced_type
    ON
        depend.refclassid = 'pg_type'::REGCLASS
        AND depend.refobjid = referenced_type.oid
INNER JOIN pg_catalog.pg_type AS pg_type
    ON
        (
            referenced_type.oid = pg_type.oid
            OR referenced_type.typelem = pg_type.oid
        )
        AND pg_type.typtype = 'd'
INNER JOIN
    pg_catalog.pg_namespace AS type_namespace
    ON pg_type.typnamespace = type_namespace.oid
WHERE
    depend.classid = sqlc.arg(system_catalog)::REGCLASS
    AND depend.objid = sqlc.arg(object_id)
    AND depend.deptype = 'n';

-- name: GetDependsOnRelations :many
-- Returns the relations (tables, views,
-- materialized views) the given object depends on, either directly (`refclassid
-- = 'pg_class'`, e.g. a policy's USING expression) or through a relation's row
-- type (`refclassid = 'pg_type'`, e.g. a function/procedure argument, its
-- RETURNS type, or a RETURNS TABLE column, including the row type's
-- automatically-created array type such as `some_table[]`). Used to order a
-- statement after the relations PostgreSQL resolves at that statement's CREATE
-- time.
SELECT DISTINCT
    pg_class.relname::TEXT AS relation_name,
    relation_namespace.nspname::TEXT AS relation_schema_name,
    pg_class.relkind::TEXT AS relation_kind
FROM pg_catalog.pg_depend AS depend
LEFT JOIN pg_catalog.pg_type AS referenced_type
    ON
        depend.refclassid = 'pg_type'::REGCLASS
        AND depend.refobjid = referenced_type.oid
LEFT JOIN pg_catalog.pg_type AS array_element_type
    ON
        referenced_type.typelem != 0
        AND referenced_type.typelem = array_element_type.oid
INNER JOIN pg_catalog.pg_class AS pg_class
    ON
        (
            (
                depend.refclassid = 'pg_class'::REGCLASS
                AND depend.refobjid = pg_class.oid
            )
            OR (
                depend.refclassid = 'pg_type'::REGCLASS
                AND pg_class.oid
                = COALESCE(
                    array_element_type.typrelid, referenced_type.typrelid
                )
            )
        )
        AND pg_class.relkind IN ('r', 'p', 'v', 'm')
INNER JOIN
    pg_catalog.pg_namespace AS relation_namespace
    ON pg_class.relnamespace = relation_namespace.oid
WHERE
    depend.classid = sqlc.arg(system_catalog)::REGCLASS
    AND depend.objid = sqlc.arg(object_id)
    AND depend.deptype = 'n'
    AND relation_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND relation_namespace.nspname !~ '^pg_toast'
    AND relation_namespace.nspname !~ '^pg_temp';


-- name: GetDependsOnRelationColumns :many
-- Returns the individual relation
-- columns the given object depends on. PostgreSQL records a reference to a
-- column (rather than the whole relation) for a SQL-standard body (`BEGIN
-- ATOMIC`), which resolves its references at CREATE time and writes each one to
-- pg_depend with the column's attribute number. A string-body SQL function
-- records no such reference; nor does plpgsql, whose body is not resolved at
-- CREATE time. Used to drop and re-create a function before a column it reads
-- is altered or dropped.
SELECT DISTINCT
    pg_class.relname::TEXT AS relation_name,
    relation_namespace.nspname::TEXT AS relation_schema_name,
    pg_attribute.attname::TEXT AS column_name
FROM pg_catalog.pg_depend AS depend
INNER JOIN
    pg_catalog.pg_class AS pg_class
    ON
        depend.refclassid = 'pg_class'::REGCLASS
        AND depend.refobjid = pg_class.oid
INNER JOIN
    pg_catalog.pg_attribute AS pg_attribute
    ON
        pg_class.oid = pg_attribute.attrelid
        AND depend.refobjsubid = pg_attribute.attnum
INNER JOIN
    pg_catalog.pg_namespace AS relation_namespace
    ON pg_class.relnamespace = relation_namespace.oid
WHERE
    depend.classid = sqlc.arg(system_catalog)::REGCLASS
    AND depend.objid = sqlc.arg(object_id)
    AND depend.deptype = 'n'
    AND depend.refobjsubid > 0
    AND pg_class.relkind IN ('r', 'p', 'v', 'm')
    AND relation_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND relation_namespace.nspname !~ '^pg_toast'
    AND relation_namespace.nspname !~ '^pg_temp';

-- name: GetExtensions :many
SELECT
    ext.oid,
    ext.extname::TEXT AS extension_name,
    ext.extversion AS extension_version,
    extension_namespace.nspname::TEXT AS schema_name,
    COALESCE(
        pg_catalog.obj_description(ext.oid, 'pg_extension'), ''
    )::TEXT AS description
FROM pg_catalog.pg_namespace AS extension_namespace
INNER JOIN
    pg_catalog.pg_extension AS ext
    ON extension_namespace.oid = ext.extnamespace
WHERE
    extension_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND extension_namespace.nspname !~ '^pg_toast'
    AND extension_namespace.nspname !~ '^pg_temp';


-- name: GetCompositeTypes :many
-- Returns one row per (composite type, attribute)
-- pair, ordered so that the consumer can rebuild attribute lists in their
-- declared order. Types with zero attributes still get a single row with
-- attribute_name = '' so the type itself is not lost.
SELECT
    pg_type.oid AS type_oid,
    rel.oid AS type_rel_oid,
    pg_type.typname::TEXT AS type_name,
    type_namespace.nspname::TEXT AS type_schema_name,
    COALESCE(att.attname, '')::TEXT AS attribute_name,
    COALESCE(
        pg_catalog.format_type(att.atttypid, att.atttypmod), ''
    )::TEXT AS attribute_type,
    COALESCE(coll.collname, '')::TEXT AS collation_name,
    COALESCE(coll_ns.nspname, '')::TEXT AS collation_schema_name,
    COALESCE(
        pg_catalog.obj_description(pg_type.oid, 'pg_type'), ''
    )::TEXT AS description,
    COALESCE(
        pg_catalog.col_description(rel.oid, att.attnum), ''
    )::TEXT AS attribute_description
FROM pg_catalog.pg_type AS pg_type
INNER JOIN
    pg_catalog.pg_namespace AS type_namespace
    ON pg_type.typnamespace = type_namespace.oid
INNER JOIN
    pg_catalog.pg_class AS rel
    -- A user-defined composite type's underlying class has relkind = 'c'.
    -- Implicit row types created for tables/views/sequences have relkind in
    -- ('r','p','v','m','S') and must be excluded.
    ON pg_type.typrelid = rel.oid AND rel.relkind = 'c'
LEFT JOIN
    pg_catalog.pg_attribute AS att
    ON
        rel.oid = att.attrelid
        AND att.attnum > 0
        AND NOT att.attisdropped
LEFT JOIN
    pg_catalog.pg_collation AS coll
    ON att.attcollation = coll.oid
LEFT JOIN
    pg_catalog.pg_namespace AS coll_ns
    ON coll.collnamespace = coll_ns.oid
WHERE
    pg_type.typtype = 'c'
    AND type_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND type_namespace.nspname !~ '^pg_toast'
    AND type_namespace.nspname !~ '^pg_temp'
    -- Exclude composite types belonging to extensions
    AND NOT EXISTS (
        SELECT ext_depend.objid
        FROM pg_catalog.pg_depend AS ext_depend
        WHERE
            ext_depend.classid = 'pg_type'::REGCLASS
            AND ext_depend.objid = pg_type.oid
            AND ext_depend.deptype = 'e'
    )
ORDER BY pg_type.oid, att.attnum;


-- name: GetDomains :many
-- Returns the user-defined domains (typtype = 'd'). The
-- base type is formatted with its typmod (e.g. `numeric(10,2)`) so it
-- round-trips through CREATE DOMAIN. A collation is only reported when it
-- differs from the base type's collation, mirroring what pg_dump emits.
SELECT
    pg_type.oid,
    pg_type.typname::TEXT AS domain_name,
    type_namespace.nspname::TEXT AS domain_schema_name,
    pg_catalog.format_type(
        pg_type.typbasetype, pg_type.typtypmod
    )::TEXT AS base_type,
    pg_type.typnotnull AS is_not_null,
    COALESCE(
        pg_catalog.pg_get_expr(pg_type.typdefaultbin, 0), ''
    )::TEXT AS default_value,
    COALESCE(coll.collname, '')::TEXT AS collation_name,
    COALESCE(coll_ns.nspname, '')::TEXT AS collation_schema_name,
    COALESCE(
        pg_catalog.obj_description(pg_type.oid, 'pg_type'), ''
    )::TEXT AS description
FROM pg_catalog.pg_type AS pg_type
INNER JOIN
    pg_catalog.pg_namespace AS type_namespace
    ON pg_type.typnamespace = type_namespace.oid
INNER JOIN
    pg_catalog.pg_type AS base_type
    ON pg_type.typbasetype = base_type.oid
LEFT JOIN
    pg_catalog.pg_collation AS coll
    ON
        pg_type.typcollation = coll.oid
        AND pg_type.typcollation != base_type.typcollation
LEFT JOIN
    pg_catalog.pg_namespace AS coll_ns
    ON coll.collnamespace = coll_ns.oid
WHERE
    pg_type.typtype = 'd'
    AND type_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND type_namespace.nspname !~ '^pg_toast'
    AND type_namespace.nspname !~ '^pg_temp'
    -- Exclude domains belonging to extensions
    AND NOT EXISTS (
        SELECT ext_depend.objid
        FROM pg_catalog.pg_depend AS ext_depend
        WHERE
            ext_depend.classid = 'pg_type'::REGCLASS
            AND ext_depend.objid = pg_type.oid
            AND ext_depend.deptype = 'e'
    )
ORDER BY pg_type.oid;


-- name: GetDomainConstraints :many
-- Returns the CHECK constraints attached to
-- the given domain. The definition is taken verbatim from pg_get_constraintdef
-- so that expressions (including calls to user-defined functions and a trailing
-- NOT VALID) round-trip exactly. Only contype = 'c' is returned: since Postgres
-- 18 a domain's NOT NULL is also a pg_constraint row (contype = 'n'), and it is
-- modelled separately so that the extracted schema is identical across
-- supported Postgres versions.
SELECT
    con.oid,
    con.conname::TEXT AS constraint_name,
    pg_catalog.pg_get_constraintdef(con.oid) AS constraint_def
FROM pg_catalog.pg_constraint AS con
WHERE
    con.contypid = sqlc.arg(domain_oid)
    AND con.contype = 'c'
ORDER BY con.conname;


-- name: GetEnums :many
SELECT
    pg_type.typname::TEXT AS enum_name,
    type_namespace.nspname::TEXT AS enum_schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    (SELECT
        ARRAY_AGG(
            pg_enum.enumlabel
            ORDER BY pg_enum.enumsortorder
        )
    FROM pg_catalog.pg_enum
    WHERE pg_enum.enumtypid = pg_type.oid)::TEXT [] AS enum_labels,
    COALESCE(
        pg_catalog.obj_description(pg_type.oid, 'pg_type'), ''
    )::TEXT AS description
FROM pg_catalog.pg_type AS pg_type
INNER JOIN
    pg_catalog.pg_namespace AS type_namespace
    ON pg_type.typnamespace = type_namespace.oid
INNER JOIN
    pg_catalog.pg_roles AS owner_role
    ON pg_type.typowner = owner_role.oid
WHERE
    pg_type.typtype = 'e'
    AND type_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND type_namespace.nspname !~ '^pg_toast'
    AND type_namespace.nspname !~ '^pg_temp'
    -- Exclude enums belonging to extensions
    AND NOT EXISTS (
        SELECT ext_depend.objid
        FROM pg_catalog.pg_depend AS ext_depend
        WHERE
            ext_depend.classid = 'pg_class'::REGCLASS
            AND ext_depend.objid = pg_type.oid
            AND ext_depend.deptype = 'e'
    );


-- name: GetTypePrivileges :many
WITH type_acl AS (
    SELECT
        pg_type.typname AS type_name,
        type_namespace.nspname AS type_schema_name,
        pg_type.typowner AS owner_oid,
        COALESCE(
            pg_type.typacl,
            pg_catalog.acldefault('T', pg_type.typowner)
        ) AS acl
    FROM pg_catalog.pg_type AS pg_type
    INNER JOIN
        pg_catalog.pg_namespace AS type_namespace
        ON pg_type.typnamespace = type_namespace.oid
    WHERE
        type_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
        AND type_namespace.nspname !~ '^pg_toast'
        AND type_namespace.nspname !~ '^pg_temp'
        -- The types this tool models: domains, enums, and user-defined
        -- composite types. A table's implicit row type is a composite type in
        -- the catalog but is not a type the plan creates or drops.
        AND (
            pg_type.typtype IN ('d', 'e')
            OR (pg_type.typtype = 'c' AND EXISTS (
                SELECT 1
                FROM pg_catalog.pg_class AS type_relation
                WHERE
                    type_relation.oid = pg_type.typrelid
                    AND type_relation.relkind = 'c'
            ))
        )
        -- Exclude types belonging to extensions
        AND NOT EXISTS (
            SELECT ext_depend.objid
            FROM pg_catalog.pg_depend AS ext_depend
            WHERE
                ext_depend.classid = 'pg_type'::REGCLASS
                AND ext_depend.objid = pg_type.oid
                AND ext_depend.deptype = 'e'
        )
),

parsed_acl AS (
    SELECT
        type_acl.type_name,
        type_acl.type_schema_name,
        type_acl.owner_oid,
        (ACLEXPLODE(type_acl.acl)).grantee AS grantee_oid,
        (ACLEXPLODE(type_acl.acl)).privilege_type AS privilege_type,
        (ACLEXPLODE(type_acl.acl)).is_grantable AS is_grantable
    FROM type_acl
)

SELECT
    pa.type_name::TEXT,
    pa.type_schema_name::TEXT,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    pa.privilege_type::TEXT AS privilege,
    pa.is_grantable
FROM parsed_acl AS pa
LEFT JOIN pg_catalog.pg_roles AS grantee_role
    ON pa.grantee_oid = grantee_role.oid
-- Exclude privileges granted to the type owner (these are implicit)
WHERE pa.grantee_oid != pa.owner_oid OR pa.grantee_oid = 0
ORDER BY pa.type_schema_name, pa.type_name, grantee, pa.privilege_type;


-- name: GetPolicies :many
WITH roles AS (
    SELECT
        oid,
        rolname
    FROM pg_catalog.pg_roles
    UNION
    (
        SELECT
            0 AS ois,
            'PUBLIC' AS role_name
    )
)

SELECT
    pol.oid,
    pol.polname::TEXT AS policy_name,
    table_c.relname::TEXT AS owning_table_name,
    table_namespace.nspname::TEXT AS owning_table_schema_name,
    pol.polpermissive AS is_permissive,
    (
        SELECT ARRAY_AGG(roles.rolname)
        FROM roles
        WHERE roles.oid = ANY(pol.polroles)
    )::TEXT [] AS applies_to,
    pol.polcmd::TEXT AS cmd,
    COALESCE(pg_catalog.pg_get_expr(
        pol.polwithcheck, pol.polrelid
    ), '')::TEXT AS check_expression,
    COALESCE(
        pg_catalog.pg_get_expr(pol.polqual, pol.polrelid), ''
    )::TEXT AS using_expression,
    (
        SELECT ARRAY_AGG(a.attname)
        FROM pg_catalog.pg_attribute AS a
        INNER JOIN pg_catalog.pg_depend AS d ON a.attnum = d.refobjsubid
        WHERE
            d.objid = pol.oid
            AND d.refobjid = table_c.oid
            AND d.refclassid = 'pg_class'::REGCLASS
            AND a.attrelid = table_c.oid
            AND NOT a.attisdropped
    )::TEXT [] AS column_names,
    COALESCE(
        pg_catalog.obj_description(pol.oid, 'pg_policy'), ''
    )::TEXT AS description
FROM pg_catalog.pg_policy AS pol
INNER JOIN pg_catalog.pg_class AS table_c ON pol.polrelid = table_c.oid
INNER JOIN
    pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
WHERE
    table_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND table_namespace.nspname !~ '^pg_toast'
    AND table_namespace.nspname !~ '^pg_temp';

-- name: GetViews :many
SELECT
    n.nspname::TEXT AS schema_name,
    c.relname::TEXT AS view_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    c.reloptions::TEXT [] AS rel_options,
    (
        SELECT
            ARRAY_AGG(DISTINCT JSONB_BUILD_OBJECT(
                'schema', dep_ns.nspname,
                'name', dep_c.relname,
                'kind', dep_c.relkind,
                'columns', (
                    SELECT
                        ARRAY_AGG(
                            a.attname::TEXT
                            ORDER BY a.attnum
                        )
                    FROM pg_catalog.pg_attribute AS a
                    WHERE
                        a.attrelid = dep_c.oid
                        AND a.attnum > 0
                        AND NOT a.attisdropped
                        AND a.attnum IN (
                        -- Get only columns that the view depends on
                            SELECT DISTINCT d3.refobjsubid
                            FROM pg_catalog.pg_depend AS d3
                            WHERE
                                d3.refobjid = dep_c.oid
                                AND d3.refobjsubid > 0
                                AND d3.classid = 'pg_rewrite'::REGCLASS
                                AND EXISTS (
                                    SELECT 1
                                    FROM pg_catalog.pg_rewrite AS rw
                                    WHERE
                                        rw.oid = d3.objid
                                        AND rw.ev_class = c.oid
                                )
                        )
                )
            ))
        FROM pg_catalog.pg_depend AS d
        INNER JOIN pg_catalog.pg_rewrite AS r ON d.objid = r.oid
        INNER JOIN pg_catalog.pg_depend AS d2 ON r.oid = d2.objid
        INNER JOIN
            pg_catalog.pg_class AS dep_c
            ON d2.refobjid = dep_c.oid AND dep_c.relkind IN ('r', 'p', 'v', 'm')
        INNER JOIN
            pg_catalog.pg_namespace AS dep_ns
            ON dep_c.relnamespace = dep_ns.oid
        -- Cast to text because pgv4/pq does not support unmarshalling JSON
        -- arrays into []json.RawMessage. Instead, they must be unmarshalled as
        -- string arrays. https://github.com/lib/pq/pull/466 Only this object's
        -- own rewrite rule counts: `d.refobjid = c.oid` alone also matches the
        -- rules of every other view that reads this one, which would report
        -- those readers as dependencies of this object.
        WHERE d.refobjid = c.oid AND r.ev_class = c.oid AND dep_c.oid != c.oid
    )::TEXT [] AS table_dependencies,
    -- The view's output columns, in attribute order. The diff uses them to
    -- decide whether a changed definition can be replaced in place or has to be
    -- dropped and re-created.
    ARRAY(
        SELECT a.attname::TEXT
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_names,
    ARRAY(
        SELECT pg_catalog.format_type(a.atttypid, a.atttypmod)
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_types,
    -- The comments on the view's output columns, in attribute order; empty for
    -- none.
    ARRAY(
        SELECT COALESCE(pg_catalog.col_description(c.oid, a.attnum), '')
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_descriptions,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    view_rule.oid AS rule_oid,
    -- The view's rewrite rule: pg_depend records the functions the definition
    -- calls against it.
    -- Not pretty-printed: the pretty form drops the parentheses of a nested OR
    -- (AND) chain, which keepNestedChains needs to keep it nested.
    PG_GET_VIEWDEF(c.oid, false) AS view_definition
FROM pg_catalog.pg_class AS c
INNER JOIN pg_catalog.pg_namespace AS n ON c.relnamespace = n.oid
INNER JOIN pg_catalog.pg_roles AS owner_role ON c.relowner = owner_role.oid
INNER JOIN
    pg_catalog.pg_rewrite AS view_rule
    ON c.oid = view_rule.ev_class AND view_rule.rulename = '_RETURN'
WHERE
    c.relkind = 'v'
    AND n.nspname NOT IN ('pg_catalog', 'information_schema')
    AND n.nspname !~ '^pg_toast'
    AND n.nspname !~ '^pg_temp'
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = c.oid
            AND depend.deptype = 'e'
    );

-- name: GetMaterializedViews :many
SELECT
    n.nspname::TEXT AS schema_name,
    c.relname::TEXT AS view_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    c.reloptions::TEXT [] AS rel_options,
    COALESCE(ts.spcname, '')::TEXT AS tablespace_name,
    -- The materialized view's output columns and their comments, in attribute
    -- order.
    ARRAY(
        SELECT a.attname::TEXT
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_names,
    ARRAY(
        SELECT pg_catalog.format_type(a.atttypid, a.atttypmod)
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_types,
    ARRAY(
        SELECT COALESCE(pg_catalog.col_description(c.oid, a.attnum), '')
        FROM pg_catalog.pg_attribute AS a
        WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        ORDER BY a.attnum
    )::TEXT [] AS column_descriptions,
    (
        SELECT
            ARRAY_AGG(DISTINCT JSONB_BUILD_OBJECT(
                'schema', dep_ns.nspname,
                'name', dep_c.relname,
                'kind', dep_c.relkind,
                'columns', (
                    SELECT
                        ARRAY_AGG(
                            a.attname::TEXT
                            ORDER BY a.attnum
                        )
                    FROM pg_catalog.pg_attribute AS a
                    WHERE
                        a.attrelid = dep_c.oid
                        AND a.attnum > 0
                        AND NOT a.attisdropped
                        AND a.attnum IN (
                        -- Get only columns that the materialized view depends
                        -- on.
                            SELECT DISTINCT d3.refobjsubid
                            FROM pg_catalog.pg_depend AS d3
                            WHERE
                                d3.refobjid = dep_c.oid
                                AND d3.refobjsubid > 0
                                AND d3.classid = 'pg_rewrite'::REGCLASS
                                AND EXISTS (
                                    SELECT 1
                                    FROM pg_catalog.pg_rewrite AS rw
                                    WHERE
                                        rw.oid = d3.objid
                                        AND rw.ev_class = c.oid
                                )
                        )
                )
            ))
        FROM pg_catalog.pg_depend AS d
        INNER JOIN pg_catalog.pg_rewrite AS r ON d.objid = r.oid
        INNER JOIN pg_catalog.pg_depend AS d2 ON r.oid = d2.objid
        INNER JOIN
            pg_catalog.pg_class AS dep_c
            ON d2.refobjid = dep_c.oid AND dep_c.relkind IN ('r', 'p', 'v', 'm')
        INNER JOIN
            pg_catalog.pg_namespace AS dep_ns
            ON dep_c.relnamespace = dep_ns.oid
        -- Cast to text because pgv4/pq does not support unmarshalling JSON
        -- arrays into []json.RawMessage. Instead, they must be unmarshalled as
        -- string arrays. https://github.com/lib/pq/pull/466 Only this object's
        -- own rewrite rule counts: `d.refobjid = c.oid` alone also matches the
        -- rules of every other view that reads this one, which would report
        -- those readers as dependencies of this object.
        WHERE d.refobjid = c.oid AND r.ev_class = c.oid AND dep_c.oid != c.oid
    )::TEXT [] AS table_dependencies,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    view_rule.oid AS rule_oid,
    -- False for a view created WITH NO DATA until it is refreshed.
    c.relispopulated AS is_populated,
    -- The materialized view's rewrite rule: pg_depend records the functions the
    -- definition calls against it.
    -- Not pretty-printed: the pretty form drops the parentheses of a nested OR
    -- (AND) chain, which keepNestedChains needs to keep it nested.
    PG_GET_VIEWDEF(c.oid, false) AS view_definition
FROM pg_catalog.pg_class AS c
INNER JOIN pg_catalog.pg_namespace AS n ON c.relnamespace = n.oid
INNER JOIN pg_catalog.pg_roles AS owner_role ON c.relowner = owner_role.oid
INNER JOIN
    pg_catalog.pg_rewrite AS view_rule
    ON c.oid = view_rule.ev_class AND view_rule.rulename = '_RETURN'
LEFT JOIN pg_catalog.pg_tablespace AS ts ON c.reltablespace = ts.oid
WHERE
    c.relkind = 'm'
    AND n.nspname NOT IN ('pg_catalog', 'information_schema')
    AND n.nspname !~ '^pg_toast'
    AND n.nspname !~ '^pg_temp'
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = c.oid
            AND depend.deptype = 'e'
    );

-- name: GetTablePrivileges :many
WITH parsed_acl AS (
    SELECT
        c.oid AS table_oid,
        c.relname AS table_name,
        n.nspname AS table_schema_name,
        c.relowner AS owner_oid,
        (ACLEXPLODE(c.relacl)).grantee AS grantee_oid,
        (ACLEXPLODE(c.relacl)).privilege_type AS privilege_type,
        (ACLEXPLODE(c.relacl)).is_grantable AS is_grantable
    FROM pg_catalog.pg_class AS c
    INNER JOIN pg_catalog.pg_namespace AS n ON c.relnamespace = n.oid
    WHERE
        n.nspname NOT IN ('pg_catalog', 'information_schema')
        AND n.nspname !~ '^pg_toast'
        AND n.nspname !~ '^pg_temp'
        AND c.relkind IN ('r', 'p', 'v', 'm')
        AND c.relacl IS NOT null
        -- Exclude tables/views/materialized views owned by extensions
        AND NOT EXISTS (
            SELECT depend.objid
            FROM pg_catalog.pg_depend AS depend
            WHERE
                depend.classid = 'pg_class'::REGCLASS
                AND depend.objid = c.oid
                AND depend.deptype = 'e'
        )
)

SELECT
    pa.table_name::TEXT,
    pa.table_schema_name::TEXT,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    pa.privilege_type::TEXT AS privilege,
    pa.is_grantable
FROM parsed_acl AS pa
LEFT JOIN pg_catalog.pg_roles AS grantee_role
    ON pa.grantee_oid = grantee_role.oid
-- Exclude privileges granted to the table owner (these are implicit)
WHERE pa.grantee_oid != pa.owner_oid OR pa.grantee_oid = 0
ORDER BY pa.table_schema_name, pa.table_name, grantee, pa.privilege_type;

-- name: GetColumnPrivileges :many
WITH parsed_acl AS (
    SELECT
        c.oid AS table_oid,
        c.relname AS table_name,
        n.nspname AS table_schema_name,
        c.relowner AS owner_oid,
        a.attname AS column_name,
        (ACLEXPLODE(a.attacl)).grantee AS grantee_oid,
        (ACLEXPLODE(a.attacl)).privilege_type AS privilege_type,
        (ACLEXPLODE(a.attacl)).is_grantable AS is_grantable
    FROM pg_catalog.pg_attribute AS a
    INNER JOIN pg_catalog.pg_class AS c ON a.attrelid = c.oid
    INNER JOIN pg_catalog.pg_namespace AS n ON c.relnamespace = n.oid
    WHERE
        n.nspname NOT IN ('pg_catalog', 'information_schema')
        AND n.nspname !~ '^pg_toast'
        AND n.nspname !~ '^pg_temp'
        AND (c.relkind = 'r' OR c.relkind = 'p')
        AND a.attacl IS NOT null
        AND a.attnum > 0
        AND NOT a.attisdropped
        -- Exclude tables owned by extensions
        AND NOT EXISTS (
            SELECT depend.objid
            FROM pg_catalog.pg_depend AS depend
            WHERE
                depend.classid = 'pg_class'::REGCLASS
                AND depend.objid = c.oid
                AND depend.deptype = 'e'
        )
)

SELECT
    pa.table_name::TEXT,
    pa.table_schema_name::TEXT,
    pa.column_name::TEXT,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    pa.privilege_type::TEXT AS privilege,
    pa.is_grantable
FROM parsed_acl AS pa
LEFT JOIN pg_catalog.pg_roles AS grantee_role
    ON pa.grantee_oid = grantee_role.oid
-- Exclude privileges granted to the table owner (these are implicit)
WHERE pa.grantee_oid != pa.owner_oid OR pa.grantee_oid = 0
ORDER BY
    pa.table_schema_name,
    pa.table_name,
    pa.column_name,
    grantee,
    pa.privilege_type;
