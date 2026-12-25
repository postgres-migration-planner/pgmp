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
-- Returns one row per (default privilege rule, grantee, privilege) triple. A
-- rule of a schema (`IN SCHEMA`) adds its grants to what a new object starts
-- with. A database-wide rule replaces what PostgreSQL gives by default (the
-- class default) and is stored whole, so its rows are the difference: what it
-- grants beyond the class default, and what it takes away from it. Grants to
-- the rule's own target role are excluded: PostgreSQL writes the owner's
-- implicit privileges into every database-wide rule.
WITH rule AS (
    SELECT
        defacl.defaclrole,
        defacl.defaclobjtype,
        defacl.defaclacl,
        COALESCE(schema_namespace.nspname, '')::TEXT AS schema_name,
        CASE
            WHEN defacl.defaclnamespace = 0
                THEN
                    CASE defacl.defaclobjtype
                        WHEN 'S' THEN ACLDEFAULT('s', defacl.defaclrole)
                        ELSE
                            ACLDEFAULT(
                                defacl.defaclobjtype, defacl.defaclrole
                            )
                    END
        END AS class_default
    FROM pg_catalog.pg_default_acl AS defacl
    LEFT JOIN
        pg_catalog.pg_namespace AS schema_namespace
        ON defacl.defaclnamespace = schema_namespace.oid
),

default_privilege AS (
    SELECT
        rule.defaclrole,
        rule.schema_name,
        rule.defaclobjtype,
        held.grantee,
        held.privilege_type,
        held.is_grantable,
        false AS is_taken_away
    FROM rule
    CROSS JOIN
        LATERAL ACLEXPLODE(
            rule.defaclacl
        ) AS held (grantor, grantee, privilege_type, is_grantable)
    WHERE
        held.grantee != rule.defaclrole
        AND NOT EXISTS (
            SELECT 1
            FROM ACLEXPLODE(rule.class_default) AS given
            WHERE
                given.grantee = held.grantee
                AND given.privilege_type = held.privilege_type
        )
    UNION ALL
    SELECT
        rule.defaclrole,
        rule.schema_name,
        rule.defaclobjtype,
        given.grantee,
        given.privilege_type,
        false AS is_grantable,
        true AS is_taken_away
    FROM rule
    CROSS JOIN
        LATERAL ACLEXPLODE(
            rule.class_default
        ) AS given (grantor, grantee, privilege_type, is_grantable)
    WHERE
        NOT EXISTS (
            SELECT 1
            FROM ACLEXPLODE(rule.defaclacl) AS held
            WHERE
                held.grantee = given.grantee
                AND held.privilege_type = given.privilege_type
        )
)

SELECT
    target_role.rolname::TEXT AS target_role,
    p.schema_name::TEXT AS schema_name,
    p.defaclobjtype::TEXT AS object_type,
    COALESCE(grantee_role.rolname, '')::TEXT AS grantee,
    p.privilege_type::TEXT AS privilege,
    p.is_grantable::BOOLEAN AS is_grantable,
    p.is_taken_away::BOOLEAN AS is_taken_away
FROM default_privilege AS p
INNER JOIN
    pg_catalog.pg_roles AS target_role
    ON p.defaclrole = target_role.oid
LEFT JOIN
    pg_catalog.pg_roles AS grantee_role
    ON p.grantee = grantee_role.oid
WHERE
    p.schema_name NOT IN ('pg_catalog', 'information_schema')
    AND p.schema_name !~ '^pg_toast'
    AND p.schema_name !~ '^pg_temp'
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
    COALESCE((
        SELECT identity_c.relname
        FROM pg_catalog.pg_index AS identity_index
        INNER JOIN pg_catalog.pg_class AS identity_c
            ON identity_index.indexrelid = identity_c.oid
        WHERE identity_index.indrelid = c.oid AND identity_index.indisreplident
    ), '')::TEXT AS replica_identity_index_name,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    COALESCE(
        c.relkind = 'p' OR c.oid IN (
            SELECT table_inherits.inhrelid
            FROM pg_catalog.pg_inherits AS table_inherits
        ), false
    )::BOOLEAN AS is_partitioned_or_partition,
    c.relpersistence = 'u' AS is_unlogged,
    EXISTS(
        SELECT 1
        FROM pg_catalog.pg_publication_rel AS pub_rel
        WHERE pub_rel.prrelid = c.oid
    ) AS is_named_by_publication
FROM pg_catalog.pg_class AS c
INNER JOIN
    pg_catalog.pg_namespace AS table_namespace
    ON c.relnamespace = table_namespace.oid
INNER JOIN pg_catalog.pg_roles AS owner_role ON c.relowner = owner_role.oid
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
    pg_catalog.format_type(a.atttypid, a.atttypmod) AS column_type,
    -- The lower identifiers are of what PostgreSQL ships.
    a.atttypid >= 16384 AS has_user_defined_type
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

-- name: GetDefaultsThatDrawNothing :many
-- Returns the columns and the domains (with an empty column name) that have a
-- default which is known to draw from no sequence. A function of PostgreSQL
-- that is not volatile does not, and neither do the volatile ones named here.
-- The stored expression names every function that it calls, also the one behind
-- an operator or a cast.
WITH stored_default AS (
    SELECT
        d.adrelid AS object_oid,
        a.attname::TEXT AS column_name,
        d.adbin::TEXT AS default_expression
    FROM pg_catalog.pg_attrdef AS d
    INNER JOIN pg_catalog.pg_attribute AS a
        ON d.adrelid = a.attrelid AND d.adnum = a.attnum
    WHERE a.attgenerated = ''
    UNION ALL
    SELECT
        t.oid AS object_oid,
        ''::TEXT AS column_name,
        t.typdefaultbin::TEXT AS default_expression
    FROM pg_catalog.pg_type AS t
    WHERE t.typtype = 'd' AND t.typdefaultbin IS NOT null
)

SELECT
    stored_default.object_oid,
    stored_default.column_name
FROM stored_default
WHERE NOT EXISTS (
    SELECT 1
    FROM
        REGEXP_MATCHES(
            stored_default.default_expression,
            ':(?:funcid|opfuncid) (\d+)',
            'g'
        ) AS function_call (oids)
    INNER JOIN pg_catalog.pg_proc AS called_proc
        ON called_proc.oid = function_call.oids[1]::OID
    WHERE
        called_proc.pronamespace != 'pg_catalog'::REGNAMESPACE
        OR (
            called_proc.provolatile = 'v'
            AND called_proc.proname NOT IN (
                'clock_timestamp', 'gen_random_uuid', 'random',
                'timeofday', 'uuidv4', 'uuidv7'
            )
        )
);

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
    -- An EXCLUDE constraint and, from PostgreSQL 18 on, one WITHOUT OVERLAPS.
    COALESCE(
        con.contype = 'x' OR (TO_JSONB(con.*) ->> 'conperiod')::BOOLEAN, false
    )::BOOLEAN AS constraint_creates_its_index,
    i.indisvalid AS index_is_valid,
    i.indisprimary AS index_is_pk,
    i.indisunique AS index_is_unique,
    index_columns.column_names,
    index_columns.column_reads,
    COALESCE(
        pg_catalog.obj_description(c.oid, 'pg_class'), ''
    )::TEXT AS description,
    COALESCE(
        pg_catalog.obj_description(con.oid, 'pg_constraint'), ''
    )::TEXT AS constraint_description,
    -- The functions the index's expressions or predicate call, as JSON objects
    -- of schema, name and identity arguments. PostgreSQL refuses to drop such a
    -- function while the index exists.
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
    )::TEXT [] AS depends_on_functions
FROM pg_catalog.pg_class AS c
INNER JOIN pg_catalog.pg_index AS i ON (c.oid = i.indexrelid)
INNER JOIN pg_catalog.pg_class AS table_c ON (i.indrelid = table_c.oid)
INNER JOIN pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
LEFT JOIN
    pg_catalog.pg_constraint AS con
    ON (c.oid = con.conindid AND con.contype IN ('p', 'u', 'x'))
-- The columns the index reads, and how. The stored expressions and predicate
-- name a column by its number, and the whole row, which reads every column, by
-- number 0. pg_depend does not tell a key from an expression.
CROSS JOIN
    LATERAL (
        SELECT
            COALESCE(
                ARRAY_AGG(
                    att.attname
                    ORDER BY att.attname
                ), '{}'
            )::TEXT [] AS column_names,
            COALESCE(
                ARRAY_AGG(
                    CASE
                        WHEN
                            CONCAT(i.indexprs, i.indpred)
                            ~ (':varattno (0|' || att.attnum || ') ')
                            THEN 'expression'
                        WHEN
                            att.attnum = ANY(
                                (i.indkey::INT2 [])[0:i.indnkeyatts - 1]
                            )
                            THEN 'key'
                        ELSE 'included'
                    END
                    ORDER BY att.attname
                ), '{}'
            )::TEXT [] AS column_reads
        FROM pg_catalog.pg_attribute AS att
        WHERE
            att.attrelid = i.indrelid
            AND att.attnum > 0
            AND NOT att.attisdropped
            AND (
                att.attnum = ANY(i.indkey::INT2 [])
                OR CONCAT(i.indexprs, i.indpred)
                ~ (':varattno (0|' || att.attnum || ') ')
            )
    ) AS index_columns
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
    AND pg_constraint.conislocal
    -- One that is NOT ENFORCED (PostgreSQL 18+) is read by
    -- GetUnmodelledObjects.
    AND COALESCE(
        (TO_JSONB(pg_constraint.*) ->> 'conenforced')::BOOLEAN, true
    );

-- name: GetNotNullConstraints :many
-- Returns the names of the NOT NULL constraints of tables. PostgreSQL has them
-- from version 18 on; before that a NOT NULL has no name and there is no row.
SELECT
    con.conname::TEXT AS constraint_name,
    table_c.relname::TEXT AS table_name,
    table_namespace.nspname::TEXT AS table_schema_name,
    att.attname::TEXT AS column_name
FROM pg_catalog.pg_constraint AS con
INNER JOIN pg_catalog.pg_class AS table_c
    ON con.conrelid = table_c.oid AND table_c.relkind IN ('r', 'p')
INNER JOIN pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
INNER JOIN pg_catalog.pg_attribute AS att
    ON con.conrelid = att.attrelid AND con.conkey[1] = att.attnum
WHERE
    con.contype = 'n'
    AND table_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND table_namespace.nspname !~ '^pg_toast'
    AND table_namespace.nspname !~ '^pg_temp'
    -- Exclude tables owned by extensions
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = table_c.oid
            AND depend.deptype = 'e'
    );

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
    -- The tables of whose row type, or of an array of it, a stored expression
    -- is: a parameter that a SQL-standard body or a parameter default uses, a
    -- field of a composite type, or a row that is cast to it.
    ARRAY(
        SELECT DISTINCT
            JSONB_BUILD_OBJECT(
                'schema', row_namespace.nspname, 'name', row_class.relname
            )::TEXT
        FROM
            REGEXP_MATCHES(
                CONCAT(pg_proc.prosqlbody, pg_proc.proargdefaults),
                ':(?:paramtype|resulttype|row_typeid) (\d+)',
                'g'
            ) AS stored_type (oids)
        INNER JOIN pg_catalog.pg_type AS expression_type
            ON expression_type.oid = stored_type.oids[1]::OID
        INNER JOIN pg_catalog.pg_class AS row_class
            ON
                row_class.reltype IN (
                    expression_type.oid, expression_type.typelem
                )
                AND row_class.relkind = 'r'
        INNER JOIN pg_catalog.pg_namespace AS row_namespace
            ON row_class.relnamespace = row_namespace.oid
    )::TEXT [] AS stored_row_types,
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
    -- Exclude functions belonging to extensions, and the constructors that
    -- PostgreSQL creates with a range type.
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_proc'::REGCLASS
            AND depend.objid = pg_proc.oid
            AND depend.deptype IN ('e', 'i')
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
-- before the tables, views and routines that use it. An expression that reads
-- an attribute, `(some_value).some_attribute`, depends on the relation of the
-- type.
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
LEFT JOIN pg_catalog.pg_class AS read_relation
    ON
        depend.refclassid = 'pg_class'::REGCLASS
        AND depend.refobjid = read_relation.oid
        AND read_relation.relkind = 'c'
INNER JOIN pg_catalog.pg_type AS referenced_type
    ON
        referenced_type.oid = CASE
            WHEN depend.refclassid = 'pg_type'::REGCLASS THEN depend.refobjid
            ELSE read_relation.reltype
        END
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

-- name: GetCompositeTypeTableColumns :many
-- Returns the table columns that hold values of the given composite type: of
-- the type itself, or of a type made of it, however deep, such as an array, a
-- domain, a range, another composite type or the row type of a relation.
WITH RECURSIVE holding_type AS (
    SELECT sqlc.arg(type_oid)::OID AS type_oid
    UNION
    SELECT COALESCE(made_of_it.oid, relation.reltype) AS type_oid
    FROM holding_type
    INNER JOIN pg_catalog.pg_depend AS depend
        ON
            depend.refclassid = 'pg_type'::REGCLASS
            AND holding_type.type_oid = depend.refobjid
    LEFT JOIN pg_catalog.pg_type AS made_of_it
        ON
            depend.classid = 'pg_type'::REGCLASS
            AND depend.objid = made_of_it.oid
            -- The default of a domain can use the type as well.
            AND (
                holding_type.type_oid IN (
                    made_of_it.typelem, made_of_it.typbasetype
                )
                OR made_of_it.typtype IN ('r', 'm')
            )
    LEFT JOIN pg_catalog.pg_class AS relation
        ON
            depend.classid = 'pg_class'::REGCLASS
            AND depend.objid = relation.oid
            AND depend.objsubid > 0
    WHERE COALESCE(made_of_it.oid, relation.reltype) != 0
)

SELECT DISTINCT
    table_namespace.nspname::TEXT AS table_schema_name,
    table_c.relname::TEXT AS table_name,
    att.attname::TEXT AS column_name
FROM holding_type
INNER JOIN pg_catalog.pg_depend AS depend
    ON
        depend.refclassid = 'pg_type'::REGCLASS
        AND holding_type.type_oid = depend.refobjid
        AND depend.classid = 'pg_class'::REGCLASS
INNER JOIN pg_catalog.pg_attribute AS att
    ON
        depend.objid = att.attrelid
        AND depend.objsubid = att.attnum
INNER JOIN pg_catalog.pg_class AS table_c
    ON
        att.attrelid = table_c.oid
        AND table_c.relkind IN ('r', 'p')
INNER JOIN pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
WHERE att.attnum > 0
ORDER BY table_schema_name, table_name, column_name;

-- name: GetCompositeTypeAttributeReaders :many
-- Returns the objects that read an attribute of the given composite type, as
-- PostgreSQL records them: it refuses to drop the attribute while one exists.
-- The kind is empty for an object of any other kind than the named ones. The
-- table is the one that the object belongs to, if any. A typed table holds
-- every attribute.
SELECT DISTINCT
    att.attname::TEXT AS attribute_name,
    CASE
        WHEN reader_proc.prokind = 'f' THEN 'function'
        WHEN reader_view.relkind = 'v' THEN 'view'
        WHEN reader_view.relkind = 'm' THEN 'materialized_view'
        WHEN reader_index.relkind = 'i' THEN 'index'
        WHEN reader_trigger.oid IS NOT null THEN 'trigger'
        WHEN reader_statistics.oid IS NOT null THEN 'statistics'
        ELSE ''
    END::TEXT AS reader_kind,
    COALESCE(reader_namespace.nspname, '')::TEXT AS reader_schema_name,
    COALESCE(
        reader_proc.proname,
        reader_view.relname,
        reader_index.relname,
        reader_trigger.tgname,
        reader_statistics.stxname,
        ''
    )::TEXT AS reader_name,
    COALESCE(
        pg_catalog.pg_get_function_identity_arguments(reader_proc.oid), ''
    )::TEXT AS reader_identity_arguments,
    COALESCE(table_namespace.nspname, '')::TEXT AS table_schema_name,
    COALESCE(table_c.relname, '')::TEXT AS table_name,
    pg_catalog.pg_describe_object(
        depend.classid, depend.objid, 0
    )::TEXT AS description
FROM pg_catalog.pg_attribute AS att
INNER JOIN pg_catalog.pg_depend AS depend
    ON
        depend.refclassid = 'pg_class'::REGCLASS
        AND att.attrelid = depend.refobjid
        AND att.attnum = depend.refobjsubid
LEFT JOIN pg_catalog.pg_proc AS reader_proc
    ON
        depend.classid = 'pg_proc'::REGCLASS
        AND depend.objid = reader_proc.oid
LEFT JOIN pg_catalog.pg_rewrite AS reader_rule
    ON
        depend.classid = 'pg_rewrite'::REGCLASS
        AND depend.objid = reader_rule.oid
LEFT JOIN pg_catalog.pg_class AS reader_view
    ON
        reader_rule.ev_class = reader_view.oid
        AND reader_rule.rulename = '_RETURN'
LEFT JOIN pg_catalog.pg_class AS reader_index
    ON
        depend.classid = 'pg_class'::REGCLASS
        AND depend.objid = reader_index.oid
LEFT JOIN pg_catalog.pg_index AS index_of_table
    ON reader_index.oid = index_of_table.indexrelid
LEFT JOIN pg_catalog.pg_trigger AS reader_trigger
    ON
        depend.classid = 'pg_trigger'::REGCLASS
        AND depend.objid = reader_trigger.oid
LEFT JOIN pg_catalog.pg_statistic_ext AS reader_statistics
    ON
        depend.classid = 'pg_statistic_ext'::REGCLASS
        AND depend.objid = reader_statistics.oid
LEFT JOIN pg_catalog.pg_constraint AS reader_constraint
    ON
        depend.classid = 'pg_constraint'::REGCLASS
        AND depend.objid = reader_constraint.oid
LEFT JOIN pg_catalog.pg_attrdef AS reader_default
    ON
        depend.classid = 'pg_attrdef'::REGCLASS
        AND depend.objid = reader_default.oid
LEFT JOIN pg_catalog.pg_policy AS reader_policy
    ON
        depend.classid = 'pg_policy'::REGCLASS
        AND depend.objid = reader_policy.oid
LEFT JOIN pg_catalog.pg_class AS table_c
    ON
        table_c.oid = COALESCE(
            index_of_table.indrelid,
            reader_trigger.tgrelid,
            reader_statistics.stxrelid,
            reader_constraint.conrelid,
            reader_default.adrelid,
            reader_policy.polrelid,
            reader_rule.ev_class
        )
        AND table_c.relkind = 'r'
LEFT JOIN pg_catalog.pg_namespace AS table_namespace
    ON table_c.relnamespace = table_namespace.oid
LEFT JOIN pg_catalog.pg_namespace AS reader_namespace
    ON
        reader_namespace.oid = COALESCE(
            reader_proc.pronamespace,
            reader_view.relnamespace,
            reader_index.relnamespace,
            reader_statistics.stxnamespace,
            table_c.relnamespace
        )
WHERE
    att.attrelid = sqlc.arg(type_relation_oid)::OID
    AND att.attnum > 0
    AND NOT att.attisdropped
UNION ALL
SELECT
    att.attname::TEXT AS attribute_name,
    '' AS reader_kind,
    '' AS reader_schema_name,
    '' AS reader_name,
    '' AS reader_identity_arguments,
    typed_table_namespace.nspname::TEXT AS table_schema_name,
    typed_table.relname::TEXT AS table_name,
    pg_catalog.pg_describe_object(
        'pg_class'::REGCLASS, typed_table.oid, 0
    )::TEXT AS description
FROM pg_catalog.pg_class AS type_relation
INNER JOIN pg_catalog.pg_attribute AS att
    ON type_relation.oid = att.attrelid
INNER JOIN pg_catalog.pg_class AS typed_table
    ON type_relation.reltype = typed_table.reloftype
INNER JOIN pg_catalog.pg_namespace AS typed_table_namespace
    ON typed_table.relnamespace = typed_table_namespace.oid
WHERE
    type_relation.oid = sqlc.arg(type_relation_oid)::OID
    AND att.attnum > 0
    AND NOT att.attisdropped
ORDER BY attribute_name, description;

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
    FORMAT_TYPE(pg_seq.seqtypid, null) AS data_type,
    seq_c.relpersistence = 'u' AS is_unlogged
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

-- name: GetDependsOnSequences :many
-- Returns the sequences that the given object names, e.g. in the `nextval` of
-- a domain's default. Used to order the object after them.
SELECT DISTINCT
    sequence_class.relname::TEXT AS sequence_name,
    sequence_namespace.nspname::TEXT AS sequence_schema_name
FROM pg_catalog.pg_depend AS depend
INNER JOIN pg_catalog.pg_class AS sequence_class
    ON
        depend.refclassid = 'pg_class'::REGCLASS
        AND depend.refobjid = sequence_class.oid
        AND sequence_class.relkind = 'S'
INNER JOIN
    pg_catalog.pg_namespace AS sequence_namespace
    ON sequence_class.relnamespace = sequence_namespace.oid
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
    )::TEXT AS attribute_description,
    pg_catalog.pg_get_userbyid(pg_type.typowner)::TEXT AS owner_name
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
    )::TEXT AS description,
    pg_catalog.pg_get_userbyid(pg_type.typowner)::TEXT AS owner_name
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

-- name: GetExtendedStatistics :many
SELECT
    stat.oid,
    stat.stxname::TEXT AS statistics_name,
    stat_namespace.nspname::TEXT AS statistics_schema_name,
    owner_role.rolname::TEXT AS owner, -- noqa: RF04
    owning_c.relname::TEXT AS owning_relation_name,
    owning_namespace.nspname::TEXT AS owning_relation_schema_name,
    owning_c.relkind::TEXT AS owning_relation_kind,
    -- The default, -1 before PostgreSQL 17 and null since, is read as -1.
    COALESCE(
        (TO_JSONB(stat.*) ->> 'stxstattarget')::INT, -1
    )::INT AS statistics_target,
    COALESCE(
        pg_catalog.obj_description(stat.oid, 'pg_statistic_ext'), ''
    )::TEXT AS description,
    pg_catalog.pg_get_statisticsobjdef(stat.oid)::TEXT AS def_stmt
FROM pg_catalog.pg_statistic_ext AS stat
INNER JOIN pg_catalog.pg_namespace AS stat_namespace
    ON stat.stxnamespace = stat_namespace.oid
INNER JOIN pg_catalog.pg_roles AS owner_role
    ON stat.stxowner = owner_role.oid
INNER JOIN pg_catalog.pg_class AS owning_c ON stat.stxrelid = owning_c.oid
INNER JOIN pg_catalog.pg_namespace AS owning_namespace
    ON owning_c.relnamespace = owning_namespace.oid
WHERE
    stat_namespace.nspname NOT IN ('pg_catalog', 'information_schema')
    AND stat_namespace.nspname !~ '^pg_toast'
    AND stat_namespace.nspname !~ '^pg_temp'
    AND NOT EXISTS (
        SELECT depend.objid
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.deptype = 'e'
            AND (depend.classid, depend.objid) IN (
                ('pg_statistic_ext'::REGCLASS, stat.oid),
                ('pg_class'::REGCLASS, owning_c.oid)
            )
    );

-- name: GetUnmodelledObjects :many
-- Returns what a schema holds and the model does not: objects of a kind without
-- a reader, and properties of modelled objects that no other query reads. A
-- property is returned only where it differs from what a newly created object
-- has. The plan refuses to change any of it, so each row carries a name for the
-- error, a definition to compare, the modelled object that brings it along when
-- dropped (part_of), and the objects it uses (depends_on).
-- A column that exists only in some PostgreSQL versions is read through
-- TO_JSONB of its row, which is null where the version does not have it.
WITH extension_member AS (
    SELECT
        depend.classid,
        depend.objid
    FROM pg_catalog.pg_depend AS depend
    WHERE depend.deptype = 'e'
),

user_namespace AS (
    SELECT
        n.oid,
        n.nspname,
        n.nspowner,
        n.nspacl
    FROM pg_catalog.pg_namespace AS n
    WHERE
        n.nspname NOT IN ('pg_catalog', 'information_schema')
        AND n.nspname !~ '^pg_toast'
        AND n.nspname !~ '^pg_temp'
),

user_relation AS (
    SELECT
        c.oid,
        c.relkind,
        c.relowner,
        c.relacl,
        c.relam,
        c.reltablespace,
        c.reltoastrelid,
        c.reloftype,
        n.nspname,
        FORMAT(
            '%s "%s"."%s"',
            CASE c.relkind
                WHEN 'v' THEN 'view'
                WHEN 'm' THEN 'materialized view'
                WHEN 'f' THEN 'foreign table'
                WHEN 'i' THEN 'index'
                WHEN 'I' THEN 'index'
                WHEN 'S' THEN 'sequence'
                ELSE 'table'
            END,
            n.nspname,
            c.relname
        ) AS title,
        JSONB_BUILD_OBJECT(
            'kind', 'relation', 'schema', n.nspname, 'name', c.relname
        ) AS reference
    FROM pg_catalog.pg_class AS c
    INNER JOIN user_namespace AS n ON c.relnamespace = n.oid
    LEFT JOIN pg_catalog.pg_index AS i ON c.oid = i.indexrelid
    WHERE
        c.relkind IN ('r', 'p', 'v', 'm', 'f', 'i', 'I', 'S')
        AND NOT EXISTS (
            SELECT 1
            FROM extension_member AS member
            WHERE
                member.classid = 'pg_class'::REGCLASS
                AND member.objid IN (c.oid, i.indrelid)
        )
),

user_column AS (
    SELECT
        r.oid AS relation_oid,
        r.nspname,
        r.relkind,
        r.relowner,
        a.attnum,
        a.attstorage,
        a.attcompression,
        a.attacl,
        t.typstorage,
        -- Some servers keep a version of their own among a column's options,
        -- which nobody declares and pg_dump leaves out.
        (
            SELECT STRING_AGG(opt.val, ', ')
            FROM UNNEST(a.attoptions) AS opt (val)
            WHERE opt.val NOT LIKE 'pg\_attver=%'
        ) AS column_options,
        COALESCE((TO_JSONB(a.*) ->> 'attstattarget')::INT, -1)
        AS statistics_target,
        FORMAT('column "%s" of %s', a.attname, r.title) AS title,
        r.reference
        || JSONB_BUILD_OBJECT('kind', 'column', 'part', a.attname) AS reference,
        r.reference
        || JSONB_BUILD_OBJECT('kind', 'column_storage', 'part', a.attname)
        AS storage_reference
    FROM user_relation AS r
    INNER JOIN pg_catalog.pg_attribute AS a ON r.oid = a.attrelid
    LEFT JOIN pg_catalog.pg_type AS t ON a.atttypid = t.oid
    WHERE a.attnum > 0 AND NOT a.attisdropped
),

user_routine AS (
    SELECT
        p.oid,
        p.prokind,
        p.proowner,
        p.proacl,
        p.proparallel,
        n.nspname,
        FORMAT(
            '%s "%s"."%s"(%s)',
            CASE p.prokind
                WHEN 'a' THEN 'aggregate'
                WHEN 'w' THEN 'window function'
                WHEN 'p' THEN 'procedure'
                ELSE 'function'
            END,
            n.nspname,
            p.proname,
            pg_catalog.pg_get_function_identity_arguments(p.oid)
        ) AS title,
        JSONB_BUILD_OBJECT(
            'kind', 'function',
            'schema', n.nspname,
            'name', p.proname,
            'identity_arguments',
            pg_catalog.pg_get_function_identity_arguments(p.oid)
        ) AS reference
    FROM pg_catalog.pg_proc AS p
    INNER JOIN user_namespace AS n ON p.pronamespace = n.oid
    WHERE NOT EXISTS (
        SELECT 1
        FROM pg_catalog.pg_depend AS depend
        WHERE
            depend.classid = 'pg_proc'::REGCLASS
            AND depend.objid = p.oid
            -- Internal: the constructors of a range type.
            AND depend.deptype IN ('e', 'i')
    )
),

user_type AS (
    SELECT
        t.oid,
        t.typtype,
        t.typowner,
        t.typacl,
        n.nspname,
        FORMAT(
            '%s "%s"."%s"',
            CASE t.typtype
                WHEN 'd' THEN 'domain'
                WHEN 'r' THEN 'range type'
                WHEN 'b' THEN 'base type'
                WHEN 'p' THEN 'shell type'
                ELSE 'type'
            END,
            n.nspname,
            t.typname
        ) AS title,
        JSONB_BUILD_OBJECT(
            'kind', 'type', 'schema', n.nspname, 'name', t.typname
        ) AS reference
    FROM pg_catalog.pg_type AS t
    INNER JOIN user_namespace AS n ON t.typnamespace = n.oid
    LEFT JOIN pg_catalog.pg_class AS row_type_of ON t.typrelid = row_type_of.oid
    WHERE
        -- A multirange comes with its range type, an array type with its
        -- element type and a row type with its relation.
        t.typtype != 'm'
        AND (t.typtype != 'c' OR row_type_of.relkind = 'c')
        AND NOT EXISTS (
            SELECT 1 FROM pg_catalog.pg_type AS element
            WHERE element.typarray = t.oid
        )
        AND NOT EXISTS (
            SELECT 1
            FROM extension_member AS member
            WHERE
                member.classid = 'pg_type'::REGCLASS
                AND member.objid = t.oid
        )
),

table_constraint AS (
    SELECT
        con.oid,
        con.contype,
        con.conindid,
        con.conkey,
        con.conrelid,
        con.convalidated,
        con.connoinherit,
        r.nspname,
        COALESCE((TO_JSONB(con.*) ->> 'conenforced')::BOOLEAN, true)
        AS is_enforced,
        FORMAT('constraint "%s" on %s', con.conname, r.title) AS title,
        r.reference
        || JSONB_BUILD_OBJECT('kind', 'constraint', 'part', con.conname)
        AS reference
    FROM pg_catalog.pg_constraint AS con
    INNER JOIN user_relation AS r ON con.conrelid = r.oid
),

domain_constraint AS (
    SELECT
        con.oid,
        t.nspname,
        FORMAT('constraint "%s" on %s', con.conname, t.title) AS title,
        CASE
            WHEN con.contype = 'c'
                THEN
                    t.reference
                    || JSONB_BUILD_OBJECT(
                        'kind', 'domain_constraint', 'part', con.conname
                    )
            ELSE t.reference
        END AS reference
    FROM pg_catalog.pg_constraint AS con
    INNER JOIN user_type AS t ON con.contypid = t.oid
),

owned_object AS (
    SELECT
        nspname,
        title,
        reference,
        relowner AS owner_oid,
        relacl AS acl,
        CASE
            WHEN relkind = 'S' THEN ACLDEFAULT('s', relowner)
            ELSE ACLDEFAULT('r', relowner)
        END AS initial_acl
    FROM user_relation
    WHERE relkind IN ('r', 'v', 'm', 'S')
    UNION ALL
    SELECT
        nspname,
        title,
        reference,
        proowner AS owner_oid,
        proacl AS acl,
        ACLDEFAULT('f', proowner) AS initial_acl
    FROM user_routine
    WHERE prokind IN ('f', 'p')
    UNION ALL
    SELECT
        nspname,
        title,
        reference,
        typowner AS owner_oid,
        typacl AS acl,
        ACLDEFAULT('T', typowner) AS initial_acl
    FROM user_type
    WHERE typtype IN ('c', 'd', 'e')
    UNION ALL
    SELECT
        nspname,
        FORMAT('schema "%s"', nspname) AS title,
        JSONB_BUILD_OBJECT('kind', 'schema', 'schema', '', 'name', nspname)
        AS reference,
        nspowner AS owner_oid,
        nspacl AS acl,
        ACLDEFAULT('n', nspowner) AS initial_acl
    FROM user_namespace
),

-- Every object that can have an ACL. default_acl_type is the class that default
-- privileges name; it is null where none apply, as for the array and row types
-- PostgreSQL makes along with another object.
object_with_acl AS (
    SELECT
        'pg_proc'::REGCLASS::OID AS classid,
        oid AS objid,
        0 AS objsubid,
        pronamespace AS namespace_oid,
        proowner AS owner_oid,
        proacl AS acl,
        ACLDEFAULT('f', proowner) AS class_default,
        'f' AS default_acl_type
    FROM pg_catalog.pg_proc
    UNION ALL
    SELECT
        'pg_class'::REGCLASS AS classid,
        oid AS objid,
        0 AS objsubid,
        relnamespace AS namespace_oid,
        relowner AS owner_oid,
        relacl AS acl,
        CASE
            WHEN relkind = 'S' THEN ACLDEFAULT('s', relowner)
            ELSE ACLDEFAULT('r', relowner)
        END AS class_default,
        CASE
            WHEN relkind = 'S' THEN 'S'
            WHEN relkind IN ('r', 'p', 'v', 'm', 'f') THEN 'r'
        END AS default_acl_type
    FROM pg_catalog.pg_class
    UNION ALL
    SELECT
        'pg_class'::REGCLASS AS classid,
        a.attrelid AS objid,
        a.attnum AS objsubid,
        c.relnamespace AS namespace_oid,
        c.relowner AS owner_oid,
        a.attacl AS acl,
        ACLDEFAULT('c', c.relowner) AS class_default,
        null AS default_acl_type
    FROM pg_catalog.pg_attribute AS a
    INNER JOIN pg_catalog.pg_class AS c ON a.attrelid = c.oid
    WHERE NOT a.attisdropped
    UNION ALL
    SELECT
        'pg_type'::REGCLASS AS classid,
        t.oid AS objid,
        0 AS objsubid,
        t.typnamespace AS namespace_oid,
        t.typowner AS owner_oid,
        t.typacl AS acl,
        ACLDEFAULT('T', t.typowner) AS class_default,
        CASE
            WHEN
                t.typtype != 'm'
                AND element.oid IS null
                AND COALESCE(row_relation.relkind, 'c') = 'c'
                THEN 'T'
        END AS default_acl_type
    FROM pg_catalog.pg_type AS t
    LEFT JOIN pg_catalog.pg_type AS element
        ON t.typelem = element.oid AND t.oid = element.typarray
    LEFT JOIN pg_catalog.pg_class AS row_relation
        ON t.typrelid = row_relation.oid
    UNION ALL
    SELECT
        'pg_namespace'::REGCLASS AS classid,
        oid AS objid,
        0 AS objsubid,
        oid AS namespace_oid,
        nspowner AS owner_oid,
        nspacl AS acl,
        ACLDEFAULT('n', nspowner) AS class_default,
        'n' AS default_acl_type
    FROM pg_catalog.pg_namespace
    UNION ALL
    SELECT
        'pg_language'::REGCLASS AS classid,
        oid AS objid,
        0 AS objsubid,
        CASE
            WHEN oid < 16384
                THEN 'pg_catalog'::REGNAMESPACE::OID
        END AS namespace_oid,
        lanowner AS owner_oid,
        lanacl AS acl,
        ACLDEFAULT('l', lanowner) AS class_default,
        null AS default_acl_type
    FROM pg_catalog.pg_language
    UNION ALL
    SELECT
        'pg_foreign_data_wrapper'::REGCLASS AS classid,
        oid AS objid,
        0 AS objsubid,
        null AS namespace_oid,
        fdwowner AS owner_oid,
        fdwacl AS acl,
        ACLDEFAULT('F', fdwowner) AS class_default,
        null AS default_acl_type
    FROM pg_catalog.pg_foreign_data_wrapper
),

-- What PostgreSQL or an extension brought. initdb does not record the ACLs it
-- gives in information_schema, so they are left out.
shipped_object AS (
    SELECT
        candidate.classid,
        candidate.objid,
        candidate.objsubid,
        candidate.owner_oid,
        candidate.class_default,
        ext.extname,
        ext_namespace.nspname AS extension_schema_name,
        init.initprivs,
        COALESCE(candidate.acl, candidate.class_default) AS acl,
        -- What a new object of the same owner, class and schema starts with.
        COALESCE(database_wide.defaclacl, candidate.class_default)
        || COALESCE(of_schema.defaclacl, '{}') AS starting_acl
    FROM object_with_acl AS candidate
    LEFT JOIN pg_catalog.pg_depend AS membership
        ON
            candidate.classid = membership.classid
            AND candidate.objid = membership.objid
            AND membership.deptype = 'e'
    LEFT JOIN pg_catalog.pg_extension AS ext ON membership.refobjid = ext.oid
    LEFT JOIN pg_catalog.pg_namespace AS ext_namespace
        ON ext.extnamespace = ext_namespace.oid
    LEFT JOIN pg_catalog.pg_init_privs AS init
        ON
            candidate.classid = init.classoid
            AND candidate.objid = init.objoid
            AND candidate.objsubid = init.objsubid
    LEFT JOIN pg_catalog.pg_default_acl AS database_wide
        ON
            candidate.owner_oid = database_wide.defaclrole
            AND candidate.default_acl_type = database_wide.defaclobjtype::TEXT
            AND database_wide.defaclnamespace = 0
    LEFT JOIN pg_catalog.pg_default_acl AS of_schema
        ON
            candidate.owner_oid = of_schema.defaclrole
            AND candidate.default_acl_type = of_schema.defaclobjtype::TEXT
            AND candidate.namespace_oid = of_schema.defaclnamespace
    WHERE
        (
            ext.oid IS NOT null
            AND (
                candidate.acl IS NOT null
                OR candidate.default_acl_type IS NOT null
            )
        )
        OR (
            -- The lower identifiers are of what PostgreSQL ships.
            candidate.objid < 16384
            AND candidate.namespace_oid = 'pg_catalog'::REGNAMESPACE
            AND candidate.acl IS NOT null
        )
),

-- What the ACL of each object means. A script of an extension that sets
-- privileges works on what the default privileges gave first, and pg_init_privs
-- holds the two together. Which of them gave a privilege is not recorded, so
-- the ones that the default privileges change must be as they leave them.
shipped_privilege AS (
    SELECT
        held.classid,
        held.objid,
        held.objsubid,
        held.owner_oid,
        held.acl,
        held.extname,
        held.extension_schema_name,
        meaning.beside_class_default,
        COALESCE(meaning.is_changed, false) AS is_changed,
        COALESCE(meaning.comes_with_extension, true) AS comes_with_extension
    FROM shipped_object AS held
    CROSS JOIN
        LATERAL (
            SELECT
                BOOL_OR(
                    entry.is_held != CASE
                        WHEN held.initprivs IS null THEN entry.is_class_default
                        ELSE entry.is_initial
                    END
                ) AS is_changed,
                -- The owner has no name here: who owns the object of an
                -- extension is not compared.
                JSONB_AGG(
                    JSONB_BUILD_ARRAY(
                        CASE
                            WHEN entry.grantee = held.owner_oid THEN 'its owner'
                            ELSE COALESCE(grantee_role.rolname, 'PUBLIC')
                        END,
                        entry.privilege_type,
                        entry.is_grantable,
                        entry.is_held
                    )
                    ORDER BY
                        entry.grantee = held.owner_oid,
                        grantee_role.rolname,
                        entry.privilege_type,
                        entry.is_grantable
                ) FILTER (WHERE entry.is_held != entry.is_class_default)
                AS beside_class_default,
                BOOL_AND(
                    entry.is_held = CASE
                        WHEN held.initprivs IS null THEN entry.is_starting
                        ELSE entry.is_initial
                    END
                    AND (
                        entry.is_starting = entry.is_class_default
                        OR entry.is_held = entry.is_starting
                    )
                ) AS comes_with_extension
            FROM (
                SELECT
                    privilege.grantee,
                    privilege.privilege_type,
                    privilege.is_grantable,
                    BOOL_OR(source.origin = 'held') AS is_held,
                    BOOL_OR(source.origin = 'initial') AS is_initial,
                    BOOL_OR(source.origin = 'starting') AS is_starting,
                    BOOL_OR(source.origin = 'class default')
                    AS is_class_default
                FROM (
                    VALUES
                    ('held', held.acl),
                    ('initial', held.initprivs),
                    ('starting', held.starting_acl),
                    ('class default', held.class_default)
                ) AS source (origin, acl)
                CROSS JOIN
                    LATERAL ACLEXPLODE(
                        source.acl
                    ) AS privilege (
                        grantor, grantee, privilege_type, is_grantable
                    )
                GROUP BY
                    privilege.grantee,
                    privilege.privilege_type,
                    privilege.is_grantable
            ) AS entry
            LEFT JOIN pg_catalog.pg_roles AS grantee_role
                ON entry.grantee = grantee_role.oid
        ) AS meaning
),

-- One row per object or property. object_class and object_id are set for a
-- whole object: its comment, owner, privileges and dependencies are added
-- below.
unmodelled AS (
    -- Every column is cast here: the other branches take their types from it.
    SELECT
        r.nspname::TEXT AS schema_name,
        FORMAT(
            '%s of %s', property.property_name, r.title
        )::TEXT AS object_name,
        TO_JSONB(property.property_value) AS definition,
        r.reference AS part_of,
        null::OID AS object_class,
        null::OID AS object_id,
        null::OID AS owner_oid,
        null::ACLITEM [] AS acl
    FROM user_relation AS r
    CROSS JOIN
        LATERAL (
            VALUES
            (
                'tablespace',
                (
                    SELECT ts.spcname::TEXT
                    FROM pg_catalog.pg_tablespace AS ts
                    -- The model holds a materialized view's tablespace.
                    WHERE ts.oid = r.reltablespace AND r.relkind != 'm'
                )
            ),
            (
                'access method',
                (
                    SELECT am.amname::TEXT
                    FROM pg_catalog.pg_am AS am
                    WHERE
                        am.oid = r.relam
                        AND r.relkind IN ('r', 'm')
                        AND am.amname != 'heap'
                )
            ),
            (
                'TOAST storage parameters',
                (
                    SELECT ARRAY_TO_STRING(toast_table.reloptions, ', ')
                    FROM pg_catalog.pg_class AS toast_table
                    WHERE toast_table.oid = r.reltoastrelid
                )
            ),
            (
                'composite type',
                CASE
                    WHEN r.reloftype != 0
                        THEN pg_catalog.format_type(r.reloftype, null)
                END
            ),
            (
                'CLUSTER mark',
                (
                    SELECT 'clustered'
                    FROM pg_catalog.pg_index AS idx
                    WHERE idx.indexrelid = r.oid AND idx.indisclustered
                )
            )
        ) AS property (property_name, property_value)
    WHERE property.property_value IS NOT null
    UNION ALL
    SELECT
        a.nspname AS schema_name,
        FORMAT('%s of %s', property.property_name, a.title) AS object_name,
        TO_JSONB(property.property_value) AS definition,
        CASE
            WHEN property.property_name IN ('storage', 'compression')
                THEN a.storage_reference
            ELSE a.reference
        END AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM user_column AS a
    CROSS JOIN
        LATERAL (
            VALUES
            (
                'storage',
                CASE
                    WHEN
                        a.relkind IN ('r', 'm') AND a.attstorage != a.typstorage
                        THEN
                            CASE a.attstorage
                                WHEN 'p' THEN 'plain'
                                WHEN 'e' THEN 'external'
                                WHEN 'm' THEN 'main'
                                ELSE 'extended'
                            END
                END
            ),
            (
                'compression',
                CASE a.attcompression
                    WHEN 'p' THEN 'pglz'
                    WHEN 'l' THEN 'lz4'
                    WHEN '' THEN null
                    ELSE a.attcompression::TEXT
                END
            ),
            (
                'statistics target',
                CASE
                    WHEN a.relkind != 'f' AND a.statistics_target >= 0
                        THEN a.statistics_target::TEXT
                END
            ),
            (
                'options',
                CASE WHEN a.relkind != 'f' THEN a.column_options END
            ),
            (
                'privileges',
                CASE
                    WHEN a.relkind IN ('v', 'm')
                        THEN (
                            SELECT
                                STRING_AGG(
                                    FORMAT(
                                        '%s to %s%s',
                                        acl.privilege_type,
                                        COALESCE(grantee.rolname, 'PUBLIC'),
                                        CASE
                                            WHEN acl.is_grantable
                                                THEN ' with grant option'
                                            ELSE ''
                                        END
                                    ),
                                    ', '
                                    ORDER BY grantee.rolname, acl.privilege_type
                                )
                            FROM ACLEXPLODE(a.attacl) AS acl
                            LEFT JOIN pg_catalog.pg_roles AS grantee
                                ON acl.grantee = grantee.oid
                            WHERE acl.grantee != a.relowner
                        )
                END
            )
        ) AS property (property_name, property_value)
    WHERE property.property_value IS NOT null
    UNION ALL
    SELECT
        a.nspname AS schema_name,
        FORMAT('default of %s', a.title) AS object_name,
        TO_JSONB(pg_catalog.pg_get_expr(d.adbin, d.adrelid)) AS definition,
        a.reference AS part_of,
        'pg_attrdef'::REGCLASS AS object_class,
        d.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM user_column AS a
    INNER JOIN pg_catalog.pg_attrdef AS d
        ON a.relation_oid = d.adrelid AND a.attnum = d.adnum
    WHERE a.relkind = 'v'
    UNION ALL
    SELECT
        o.nspname AS schema_name,
        FORMAT(
            'privileges revoked from the owner of %s', o.title
        ) AS object_name,
        TO_JSONB(revoked.privilege_list) AS definition,
        o.reference AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM owned_object AS o
    CROSS JOIN
        LATERAL (
            SELECT
                STRING_AGG(
                    initial.privilege_type, ', '
                    ORDER BY initial.privilege_type
                ) AS privilege_list
            FROM
                ACLEXPLODE(o.initial_acl) AS initial
            WHERE
                initial.grantee = o.owner_oid
                AND NOT EXISTS (
                    SELECT 1
                    FROM ACLEXPLODE(o.acl) AS held
                    WHERE
                        held.grantee = o.owner_oid
                        AND held.privilege_type = initial.privilege_type
                )
        ) AS revoked
    WHERE o.acl IS NOT null AND revoked.privilege_list IS NOT null
    UNION ALL
    SELECT
        con.nspname AS schema_name,
        FORMAT('NOT ENFORCED %s', con.title) AS object_name,
        TO_JSONB(pg_catalog.pg_get_constraintdef(con.oid)) AS definition,
        con.reference AS part_of,
        'pg_constraint'::REGCLASS AS object_class,
        con.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM table_constraint AS con
    WHERE con.contype = 'c' AND NOT con.is_enforced
    UNION ALL
    SELECT
        con.nspname AS schema_name,
        FORMAT(
            '%s NOT NULL of %s',
            CASE
                WHEN con.convalidated THEN 'NO INHERIT' ELSE 'NOT VALID'
            END,
            a.title
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'validated', con.convalidated, 'no_inherit', con.connoinherit
        ) AS definition,
        a.reference AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM table_constraint AS con
    INNER JOIN user_column AS a
        ON con.conrelid = a.relation_oid AND a.attnum = ANY(con.conkey)
    WHERE con.contype = 'n' AND (con.connoinherit OR NOT con.convalidated)
    UNION ALL
    SELECT
        con.nspname AS schema_name,
        FORMAT('comment on %s', con.title) AS object_name,
        TO_JSONB(description.description) AS definition,
        con.reference AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM (
        SELECT
            domain_constraint.oid,
            domain_constraint.nspname,
            domain_constraint.title,
            domain_constraint.reference
        FROM domain_constraint
        UNION ALL
        SELECT
            table_constraint.oid,
            table_constraint.nspname,
            table_constraint.title,
            table_constraint.reference
        FROM table_constraint
        -- The model holds the comments on the other kinds.
        WHERE table_constraint.contype IN ('n', 't')
    ) AS con
    INNER JOIN pg_catalog.pg_description AS description
        ON
            con.oid = description.objoid
            AND description.classoid = 'pg_constraint'::REGCLASS
    UNION ALL
    SELECT
        con.nspname AS schema_name,
        FORMAT('disabled triggers of %s', con.title) AS object_name,
        JSONB_AGG(
            FORMAT(
                '%s on %s: %s',
                trig.tgfoid::REGPROC, trig.tgrelid::REGCLASS, trig.tgenabled
            )
            ORDER BY trig.tgrelid::REGCLASS::TEXT, trig.tgfoid::REGPROC::TEXT
        ) AS definition,
        CASE
            WHEN con.contype = 'f' THEN con.reference
            ELSE idx.reference
        END AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM table_constraint AS con
    INNER JOIN pg_catalog.pg_trigger AS trig ON con.oid = trig.tgconstraint
    LEFT JOIN user_relation AS idx ON con.conindid = idx.oid
    WHERE trig.tgisinternal AND trig.tgenabled != 'O'
    GROUP BY
        con.oid, con.nspname, con.title, con.contype, con.reference,
        idx.reference
    UNION ALL
    SELECT
        r.nspname AS schema_name,
        FORMAT(
            'rule "%s" on %s', rewrite_rule.rulename, r.title
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'definition', pg_catalog.pg_get_ruledef(rewrite_rule.oid),
            'enabled', rewrite_rule.ev_enabled
        ) AS definition,
        r.reference AS part_of,
        'pg_rewrite'::REGCLASS AS object_class,
        rewrite_rule.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_rewrite AS rewrite_rule
    INNER JOIN user_relation AS r ON rewrite_rule.ev_class = r.oid
    WHERE rewrite_rule.rulename != '_RETURN'
    UNION ALL
    SELECT
        p.nspname AS schema_name,
        p.title AS object_name,
        JSONB_BUILD_OBJECT(
            'arguments', pg_catalog.pg_get_function_arguments(p.oid),
            'result', pg_catalog.pg_get_function_result(p.oid),
            'parallel', p.proparallel,
            'state_type', pg_catalog.format_type(agg.aggtranstype, null),
            'moving_state_type',
            pg_catalog.format_type(agg.aggmtranstype, null),
            'sort_operator', agg.aggsortop::REGOPERATOR::TEXT
        ) || (
            TO_JSONB(agg.*)
            - ARRAY['aggfnoid', 'aggtranstype', 'aggmtranstype', 'aggsortop']
        ) AS definition,
        null AS part_of,
        'pg_proc'::REGCLASS AS object_class,
        p.oid AS object_id,
        p.proowner AS owner_oid,
        COALESCE(p.proacl, ACLDEFAULT('f', p.proowner)) AS acl
    FROM user_routine AS p
    INNER JOIN pg_catalog.pg_aggregate AS agg ON p.oid = agg.aggfnoid
    UNION ALL
    SELECT
        p.nspname AS schema_name,
        p.title AS object_name,
        TO_JSONB(pg_catalog.pg_get_functiondef(p.oid)) AS definition,
        null AS part_of,
        'pg_proc'::REGCLASS AS object_class,
        p.oid AS object_id,
        p.proowner AS owner_oid,
        COALESCE(p.proacl, ACLDEFAULT('f', p.proowner)) AS acl
    FROM user_routine AS p
    WHERE p.prokind = 'w'
    UNION ALL
    SELECT
        t.nspname AS schema_name,
        t.title AS object_name,
        (
            TO_JSONB(pg_type.*)
            - ARRAY[
                'oid', 'typname', 'typnamespace', 'typowner', 'typrelid',
                'typelem', 'typarray', 'typbasetype', 'typcollation',
                'typdefaultbin', 'typacl'
            ]
        ) || JSONB_BUILD_OBJECT(
            'element', pg_catalog.format_type(pg_type.typelem, null),
            'is_collatable', pg_type.typcollation != 0,
            'range', (
                SELECT
                    JSONB_BUILD_OBJECT(
                        'subtype', pg_catalog.format_type(rng.rngsubtype, null),
                        'multirange',
                        pg_catalog.format_type(rng.rngmultitypid, null),
                        'canonical', rng.rngcanonical::REGPROC,
                        'subdiff', rng.rngsubdiff::REGPROC,
                        'operator_class', opclass.opcname,
                        'collation', coll.collname
                    )
                FROM pg_catalog.pg_range AS rng
                LEFT JOIN pg_catalog.pg_opclass AS opclass
                    ON rng.rngsubopc = opclass.oid
                LEFT JOIN pg_catalog.pg_collation AS coll
                    ON rng.rngcollation = coll.oid
                WHERE rng.rngtypid = t.oid
            )
        ) AS definition,
        null AS part_of,
        'pg_type'::REGCLASS AS object_class,
        t.oid AS object_id,
        t.typowner AS owner_oid,
        COALESCE(t.typacl, ACLDEFAULT('T', t.typowner)) AS acl
    FROM user_type AS t
    INNER JOIN pg_catalog.pg_type ON t.oid = pg_type.oid
    WHERE t.typtype IN ('b', 'r', 'p')
    UNION ALL
    SELECT
        r.nspname AS schema_name,
        r.title AS object_name,
        JSONB_BUILD_OBJECT(
            'server', srv.srvname,
            'options', MD5(foreign_table.ftoptions::TEXT),
            'columns', (
                SELECT
                    JSONB_AGG(
                        JSONB_BUILD_OBJECT(
                            'name', a.attname,
                            'type',
                            pg_catalog.format_type(a.atttypid, a.atttypmod),
                            'not_null', a.attnotnull,
                            'default',
                            pg_catalog.pg_get_expr(d.adbin, d.adrelid),
                            'collation', a.attcollation::REGCOLLATION,
                            'options', MD5(a.attfdwoptions::TEXT),
                            'comment',
                            pg_catalog.col_description(a.attrelid, a.attnum)
                        )
                        ORDER BY a.attnum
                    )
                FROM pg_catalog.pg_attribute AS a
                LEFT JOIN pg_catalog.pg_attrdef AS d
                    ON a.attrelid = d.adrelid AND a.attnum = d.adnum
                WHERE
                    a.attrelid = r.oid AND a.attnum > 0 AND NOT a.attisdropped
            ),
            'constraints', (
                SELECT
                    JSONB_OBJECT_AGG(
                        con.conname, pg_catalog.pg_get_constraintdef(con.oid)
                    )
                FROM pg_catalog.pg_constraint AS con
                WHERE con.conrelid = r.oid AND con.contype = 'c'
            )
        ) AS definition,
        null AS part_of,
        'pg_class'::REGCLASS AS object_class,
        r.oid AS object_id,
        r.relowner AS owner_oid,
        COALESCE(r.relacl, ACLDEFAULT('r', r.relowner)) AS acl
    FROM user_relation AS r
    INNER JOIN pg_catalog.pg_foreign_table AS foreign_table
        ON r.oid = foreign_table.ftrelid
    INNER JOIN pg_catalog.pg_foreign_server AS srv
        ON foreign_table.ftserver = srv.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'operator "%s".%s (%s, %s)',
            n.nspname,
            opr.oprname,
            CASE
                WHEN opr.oprleft = 0 THEN 'NONE'
                ELSE pg_catalog.format_type(opr.oprleft, null)
            END,
            pg_catalog.format_type(opr.oprright, null)
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'result', pg_catalog.format_type(opr.oprresult, null),
            'function', opr.oprcode::REGPROCEDURE,
            'restrict', opr.oprrest,
            'join', opr.oprjoin,
            'commutator', opr.oprcom::REGOPERATOR,
            'negator', opr.oprnegate::REGOPERATOR,
            'merges', opr.oprcanmerge,
            'hashes', opr.oprcanhash
        ) AS definition,
        null AS part_of,
        'pg_operator'::REGCLASS AS object_class,
        opr.oid AS object_id,
        opr.oprowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_operator AS opr
    INNER JOIN user_namespace AS n ON opr.oprnamespace = n.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'operator family "%s"."%s" using %s',
            n.nspname, opfam.opfname, am.amname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'operators', (
                SELECT
                    JSONB_AGG(
                        JSONB_BUILD_OBJECT(
                            'strategy', member.amopstrategy,
                            'purpose', member.amoppurpose,
                            'operator', member.amopopr::REGOPERATOR
                        )
                        ORDER BY
                            member.amopstrategy,
                            member.amopopr::REGOPERATOR::TEXT
                    )
                FROM pg_catalog.pg_amop AS member
                WHERE member.amopfamily = opfam.oid
            ),
            'functions', (
                SELECT
                    JSONB_AGG(
                        JSONB_BUILD_OBJECT(
                            'number', member.amprocnum,
                            'left',
                            pg_catalog.format_type(member.amproclefttype, null),
                            'right',
                            pg_catalog.format_type(
                                member.amprocrighttype, null
                            ),
                            'function', member.amproc::REGPROCEDURE
                        )
                        ORDER BY
                            member.amprocnum,
                            member.amproc::REGPROCEDURE::TEXT
                    )
                FROM pg_catalog.pg_amproc AS member
                WHERE member.amprocfamily = opfam.oid
            )
        ) AS definition,
        null AS part_of,
        'pg_opfamily'::REGCLASS AS object_class,
        opfam.oid AS object_id,
        opfam.opfowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_opfamily AS opfam
    INNER JOIN user_namespace AS n ON opfam.opfnamespace = n.oid
    INNER JOIN pg_catalog.pg_am AS am ON opfam.opfmethod = am.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'operator class "%s"."%s" using %s',
            n.nspname, opclass.opcname, am.amname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'type', pg_catalog.format_type(opclass.opcintype, null),
            'storage', pg_catalog.format_type(opclass.opckeytype, null),
            'family', opfam.opfname,
            'default', opclass.opcdefault
        ) AS definition,
        null AS part_of,
        'pg_opclass'::REGCLASS AS object_class,
        opclass.oid AS object_id,
        opclass.opcowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_opclass AS opclass
    INNER JOIN user_namespace AS n ON opclass.opcnamespace = n.oid
    INNER JOIN pg_catalog.pg_am AS am ON opclass.opcmethod = am.oid
    INNER JOIN pg_catalog.pg_opfamily AS opfam
        ON opclass.opcfamily = opfam.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT('collation "%s"."%s"', n.nspname, coll.collname) AS object_name,
        JSONB_BUILD_OBJECT(
            'provider', coll.collprovider,
            'is_deterministic', coll.collisdeterministic,
            'encoding', coll.collencoding,
            'collate', coll.collcollate,
            'ctype', coll.collctype,
            -- The column was renamed in PostgreSQL 17.
            'locale', COALESCE(
                TO_JSONB(coll.*) ->> 'colllocale',
                TO_JSONB(coll.*) ->> 'colliculocale'
            ),
            'rules', TO_JSONB(coll.*) ->> 'collicurules'
        ) AS definition,
        null AS part_of,
        'pg_collation'::REGCLASS AS object_class,
        coll.oid AS object_id,
        coll.collowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_collation AS coll
    INNER JOIN user_namespace AS n ON coll.collnamespace = n.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT('conversion "%s"."%s"', n.nspname, conv.conname) AS object_name,
        TO_JSONB(conv.*)
        - ARRAY['oid', 'conname', 'connamespace', 'conowner'] AS definition,
        null AS part_of,
        'pg_conversion'::REGCLASS AS object_class,
        conv.oid AS object_id,
        conv.conowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_conversion AS conv
    INNER JOIN user_namespace AS n ON conv.connamespace = n.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'text search configuration "%s"."%s"', n.nspname, cfg.cfgname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'parser', prs.prsname,
            'mappings', (
                SELECT
                    JSONB_AGG(
                        JSONB_BUILD_ARRAY(
                            token_mapping.maptokentype,
                            token_mapping.mapseqno,
                            token_mapping.mapdict::REGDICTIONARY
                        )
                        ORDER BY
                            token_mapping.maptokentype, token_mapping.mapseqno
                    )
                FROM pg_catalog.pg_ts_config_map AS token_mapping
                WHERE token_mapping.mapcfg = cfg.oid
            )
        ) AS definition,
        null AS part_of,
        'pg_ts_config'::REGCLASS AS object_class,
        cfg.oid AS object_id,
        cfg.cfgowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_ts_config AS cfg
    INNER JOIN user_namespace AS n ON cfg.cfgnamespace = n.oid
    INNER JOIN pg_catalog.pg_ts_parser AS prs ON cfg.cfgparser = prs.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'text search dictionary "%s"."%s"', n.nspname, dict.dictname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'template', tmpl.tmplname, 'options', dict.dictinitoption
        ) AS definition,
        null AS part_of,
        'pg_ts_dict'::REGCLASS AS object_class,
        dict.oid AS object_id,
        dict.dictowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_ts_dict AS dict
    INNER JOIN user_namespace AS n ON dict.dictnamespace = n.oid
    INNER JOIN pg_catalog.pg_ts_template AS tmpl
        ON dict.dicttemplate = tmpl.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'text search parser "%s"."%s"', n.nspname, prs.prsname
        ) AS object_name,
        TO_JSONB(prs.*)
        - ARRAY['oid', 'prsname', 'prsnamespace'] AS definition,
        null AS part_of,
        'pg_ts_parser'::REGCLASS AS object_class,
        prs.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_ts_parser AS prs
    INNER JOIN user_namespace AS n ON prs.prsnamespace = n.oid
    UNION ALL
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'text search template "%s"."%s"', n.nspname, tmpl.tmplname
        ) AS object_name,
        TO_JSONB(tmpl.*)
        - ARRAY['oid', 'tmplname', 'tmplnamespace'] AS definition,
        null AS part_of,
        'pg_ts_template'::REGCLASS AS object_class,
        tmpl.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_ts_template AS tmpl
    INNER JOIN user_namespace AS n ON tmpl.tmplnamespace = n.oid
    UNION ALL
    -- What follows belongs to the database and to no schema.
    SELECT
        '' AS schema_name,
        FORMAT('publication "%s"', pub.pubname) AS object_name,
        -- PostgreSQL 18 and later publish generated columns when asked to.
        (
            TO_JSONB(pub.*)
            - ARRAY['oid', 'pubname', 'pubowner', 'pubgencols']
        ) || JSONB_BUILD_OBJECT(
            'generated_columns', NULLIF(TO_JSONB(pub.*) ->> 'pubgencols', 'n')
        ) AS definition,
        null AS part_of,
        'pg_publication'::REGCLASS AS object_class,
        pub.oid AS object_id,
        pub.pubowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_publication AS pub
    UNION ALL
    SELECT
        r.nspname AS schema_name,
        FORMAT(
            '%s in publication "%s"', r.title, pub.pubname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'columns', (
                SELECT
                    JSONB_AGG(
                        a.attname
                        ORDER BY a.attname
                    )
                FROM pg_catalog.pg_attribute AS a
                WHERE
                    a.attrelid = r.oid
                    AND TO_JSONB(pub_rel.*) -> 'prattrs' @> TO_JSONB(a.attnum)
            ),
            'row_filter', (
                SELECT TO_JSONB(described.*) ->> 'rowfilter'
                FROM pg_catalog.pg_publication_tables AS described
                WHERE
                    described.pubname = pub.pubname
                    AND described.schemaname = r.nspname
                    AND described.tablename = r.reference ->> 'name'
            )
        ) AS definition,
        r.reference AS part_of,
        'pg_publication_rel'::REGCLASS AS object_class,
        pub_rel.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_publication_rel AS pub_rel
    INNER JOIN pg_catalog.pg_publication AS pub
        ON pub_rel.prpubid = pub.oid
    INNER JOIN user_relation AS r ON pub_rel.prrelid = r.oid
    UNION ALL
    -- pg_publication_namespace exists from PostgreSQL 15 on, so it is read
    -- through the dependencies it records.
    SELECT
        n.nspname AS schema_name,
        FORMAT(
            'schema "%s" in publication "%s"', n.nspname, pub.pubname
        ) AS object_name,
        'true' AS definition,
        JSONB_BUILD_OBJECT('kind', 'schema', 'schema', '', 'name', n.nspname)
        AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_depend AS depend
    INNER JOIN pg_catalog.pg_class AS membership_catalog
        ON
            depend.classid = membership_catalog.oid
            AND membership_catalog.relname = 'pg_publication_namespace'
    INNER JOIN user_namespace AS n
        ON
            depend.refclassid = 'pg_namespace'::REGCLASS
            AND depend.refobjid = n.oid
    INNER JOIN pg_catalog.pg_depend AS publication_depend
        ON
            depend.classid = publication_depend.classid
            AND depend.objid = publication_depend.objid
            AND publication_depend.refclassid = 'pg_publication'::REGCLASS
    INNER JOIN pg_catalog.pg_publication AS pub
        ON publication_depend.refobjid = pub.oid
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT('event trigger "%s"', evt.evtname) AS object_name,
        JSONB_BUILD_OBJECT(
            'event', evt.evtevent,
            'function', evt.evtfoid::REGPROCEDURE,
            'enabled', evt.evtenabled,
            'tags', evt.evttags
        ) AS definition,
        null AS part_of,
        'pg_event_trigger'::REGCLASS AS object_class,
        evt.oid AS object_id,
        evt.evtowner AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_event_trigger AS evt
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT(
            'cast from %s to %s',
            pg_catalog.format_type(cst.castsource, null),
            pg_catalog.format_type(cst.casttarget, null)
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'function', cst.castfunc::REGPROCEDURE,
            'context', cst.castcontext,
            'method', cst.castmethod
        ) AS definition,
        null AS part_of,
        'pg_cast'::REGCLASS AS object_class,
        cst.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_cast AS cst
    WHERE
        -- The lower identifiers are the casts PostgreSQL ships with.
        cst.oid >= 16384
        -- Internal: the cast of a range type to its multirange type.
        AND NOT EXISTS (
            SELECT 1
            FROM pg_catalog.pg_depend AS depend
            WHERE
                depend.classid = 'pg_cast'::REGCLASS
                AND depend.objid = cst.oid
                AND depend.deptype = 'i'
        )
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT(
            'transform for %s language "%s"',
            pg_catalog.format_type(trf.trftype, null), lang.lanname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'from_sql', trf.trffromsql::REGPROCEDURE,
            'to_sql', trf.trftosql::REGPROCEDURE
        ) AS definition,
        null AS part_of,
        'pg_transform'::REGCLASS AS object_class,
        trf.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_transform AS trf
    INNER JOIN pg_catalog.pg_language AS lang ON trf.trflang = lang.oid
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT('language "%s"', lang.lanname) AS object_name,
        JSONB_BUILD_OBJECT(
            'trusted', lang.lanpltrusted,
            'handler', lang.lanplcallfoid::REGPROCEDURE,
            'inline', lang.laninline::REGPROCEDURE,
            'validator', lang.lanvalidator::REGPROCEDURE
        ) AS definition,
        null AS part_of,
        'pg_language'::REGCLASS AS object_class,
        lang.oid AS object_id,
        lang.lanowner AS owner_oid,
        COALESCE(lang.lanacl, ACLDEFAULT('l', lang.lanowner)) AS acl
    FROM pg_catalog.pg_language AS lang
    WHERE lang.lanname NOT IN ('internal', 'c', 'sql')
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT('access method "%s"', am.amname) AS object_name,
        JSONB_BUILD_OBJECT(
            'handler', am.amhandler, 'type', am.amtype
        ) AS definition,
        null AS part_of,
        'pg_am'::REGCLASS AS object_class,
        am.oid AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_am AS am
    WHERE am.oid >= 16384
    UNION ALL
    -- The options of foreign objects can hold credentials: only whether they
    -- differ is read.
    SELECT
        '' AS schema_name,
        FORMAT('foreign-data wrapper "%s"', fdw.fdwname) AS object_name,
        JSONB_BUILD_OBJECT(
            'handler', fdw.fdwhandler::REGPROCEDURE,
            'validator', fdw.fdwvalidator::REGPROCEDURE,
            'options', MD5(fdw.fdwoptions::TEXT)
        ) AS definition,
        null AS part_of,
        'pg_foreign_data_wrapper'::REGCLASS AS object_class,
        fdw.oid AS object_id,
        fdw.fdwowner AS owner_oid,
        COALESCE(fdw.fdwacl, ACLDEFAULT('F', fdw.fdwowner)) AS acl
    FROM pg_catalog.pg_foreign_data_wrapper AS fdw
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT('foreign server "%s"', srv.srvname) AS object_name,
        JSONB_BUILD_OBJECT(
            'wrapper', fdw.fdwname,
            'type', srv.srvtype,
            'version', srv.srvversion,
            'options', MD5(srv.srvoptions::TEXT)
        ) AS definition,
        null AS part_of,
        'pg_foreign_server'::REGCLASS AS object_class,
        srv.oid AS object_id,
        srv.srvowner AS owner_oid,
        COALESCE(srv.srvacl, ACLDEFAULT('S', srv.srvowner)) AS acl
    FROM pg_catalog.pg_foreign_server AS srv
    INNER JOIN pg_catalog.pg_foreign_data_wrapper AS fdw
        ON srv.srvfdw = fdw.oid
    UNION ALL
    SELECT
        '' AS schema_name,
        FORMAT(
            'user mapping for %s on foreign server "%s"',
            user_map.usename, user_map.srvname
        ) AS object_name,
        JSONB_BUILD_OBJECT('options', MD5(user_map.umoptions::TEXT))
        AS definition,
        null AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_user_mappings AS user_map
    UNION ALL
    -- The other extensions are modelled (GetExtensions).
    SELECT
        '' AS schema_name,
        FORMAT(
            'extension "%s" in schema "%s"', ext.extname, n.nspname
        ) AS object_name,
        TO_JSONB(ext.extversion) AS definition,
        null AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_extension AS ext
    INNER JOIN pg_catalog.pg_namespace AS n ON ext.extnamespace = n.oid
    WHERE
        n.nspname IN ('pg_catalog', 'information_schema')
        AND ext.extname != 'plpgsql'
    UNION ALL
    SELECT
        COALESCE(described_as.schema, '') AS schema_name,
        FORMAT(
            'security label of provider "%s" on %s %s',
            seclabel.provider, described_as.type, described_as.identity
        ) AS object_name,
        TO_JSONB(seclabel.label) AS definition,
        r.reference AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_seclabel AS seclabel
    CROSS JOIN
        LATERAL pg_catalog.pg_identify_object(
            seclabel.classoid, seclabel.objoid, seclabel.objsubid
        ) AS described_as
    LEFT JOIN user_relation AS r
        ON seclabel.classoid = 'pg_class'::REGCLASS AND seclabel.objoid = r.oid
    UNION ALL
    SELECT
        COALESCE(described_as.schema, '') AS schema_name,
        FORMAT(
            'dependency of %s %s on extension "%s"',
            described_as.type, described_as.identity, ext.extname
        ) AS object_name,
        'true' AS definition,
        COALESCE(r.reference, p.reference) AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM pg_catalog.pg_depend AS depend
    INNER JOIN pg_catalog.pg_extension AS ext
        ON
            depend.refclassid = 'pg_extension'::REGCLASS
            AND depend.refobjid = ext.oid
    CROSS JOIN
        LATERAL pg_catalog.pg_identify_object(
            depend.classid, depend.objid, 0
        ) AS described_as
    LEFT JOIN user_relation AS r
        ON depend.classid = 'pg_class'::REGCLASS AND depend.objid = r.oid
    LEFT JOIN user_routine AS p
        ON depend.classid = 'pg_proc'::REGCLASS AND depend.objid = p.oid
    WHERE depend.deptype = 'x'
    UNION ALL
    -- Privileges of what PostgreSQL ships that differ from the ones initdb
    -- gave. It belongs to the database rather than to a schema.
    SELECT
        '' AS schema_name,
        FORMAT(
            'privileges of %s %s', described_as.type, described_as.identity
        ) AS object_name,
        '{}' AS definition,
        null AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        shipped.acl
    FROM shipped_privilege AS shipped
    CROSS JOIN
        LATERAL pg_catalog.pg_identify_object(
            shipped.classid, shipped.objid, shipped.objsubid
        ) AS described_as
    WHERE shipped.extname IS null AND shipped.is_changed
    UNION ALL
    -- Privileges of an extension's objects that differ from the class default,
    -- whatever set them.
    SELECT
        COALESCE(NULLIF(described_as.schema, 'pg_catalog'), '') AS schema_name,
        FORMAT(
            'privileges of %s %s of extension "%s"',
            described_as.type, described_as.identity, member.extname
        ) AS object_name,
        JSONB_BUILD_OBJECT(
            'privileges', member.beside_class_default
        ) AS definition,
        JSONB_BUILD_OBJECT(
            'kind', 'extension',
            'schema', member.extension_schema_name,
            'name', member.extname,
            'comes_with_it', member.comes_with_extension
        ) AS part_of,
        null AS object_class,
        null AS object_id,
        null AS owner_oid,
        null AS acl
    FROM shipped_privilege AS member
    CROSS JOIN
        LATERAL pg_catalog.pg_identify_object(
            member.classid, member.objid, member.objsubid
        ) AS described_as
    WHERE
        member.extname IS NOT null AND member.beside_class_default IS NOT null
    UNION ALL
    -- One row for an extension with an object that has the class default where
    -- the default privileges give something else.
    SELECT DISTINCT
        COALESCE(NULLIF(member.extension_schema_name, 'pg_catalog'), '')
        AS schema_name,
        FORMAT('extension "%s"', member.extname) AS object_name,
        '{}'::JSONB AS definition,
        JSONB_BUILD_OBJECT(
            'kind', 'extension',
            'schema', member.extension_schema_name,
            'name', member.extname,
            'precedes_default_privileges', true
        ) AS part_of,
        null::OID AS object_class,
        null::OID AS object_id,
        null::OID AS owner_oid,
        null::ACLITEM [] AS acl
    FROM shipped_privilege AS member
    WHERE
        member.extname IS NOT null
        AND member.beside_class_default IS null
        AND NOT member.comes_with_extension
)

SELECT
    unmodelled.object_name,
    unmodelled.schema_name::TEXT AS schema_name,
    JSONB_STRIP_NULLS(
        JSONB_BUILD_OBJECT(
            'definition', unmodelled.definition,
            'owner', pg_catalog.pg_get_userbyid(unmodelled.owner_oid),
            'comment', (
                SELECT description.description
                FROM pg_catalog.pg_description AS description
                WHERE
                    description.classoid = unmodelled.object_class
                    AND description.objoid = unmodelled.object_id
                    AND description.objsubid = 0
            ),
            'privileges', (
                SELECT
                    JSONB_AGG(
                        JSONB_BUILD_ARRAY(
                            COALESCE(grantee.rolname, 'PUBLIC'),
                            acl.privilege_type,
                            acl.is_grantable
                        )
                        ORDER BY
                            COALESCE(grantee.rolname, 'PUBLIC'),
                            acl.privilege_type
                    )
                FROM ACLEXPLODE(unmodelled.acl) AS acl
                LEFT JOIN pg_catalog.pg_roles AS grantee
                    ON acl.grantee = grantee.oid
            )
        )
    )::TEXT AS definition,
    COALESCE(unmodelled.part_of::TEXT, '')::TEXT AS part_of,
    ARRAY(
        SELECT DISTINCT
            COALESCE(
                used_routine.reference,
                relation.reference
                || CASE
                    WHEN att.attname IS null THEN '{}'
                    ELSE
                        JSONB_BUILD_OBJECT(
                            'kind', 'column', 'part', att.attname
                        )
                END,
                row_type_relation.reference,
                used_type.reference
            )::TEXT
        FROM pg_catalog.pg_depend AS depend
        LEFT JOIN user_routine AS used_routine
            ON
                depend.refclassid = 'pg_proc'::REGCLASS
                AND depend.refobjid = used_routine.oid
        LEFT JOIN user_relation AS relation
            ON
                depend.refclassid = 'pg_class'::REGCLASS
                AND depend.refobjid = relation.oid
        LEFT JOIN pg_catalog.pg_attribute AS att
            ON
                relation.oid = att.attrelid
                AND depend.refobjsubid = att.attnum
                AND att.attnum > 0
        LEFT JOIN pg_catalog.pg_type AS referenced_type
            ON
                depend.refclassid = 'pg_type'::REGCLASS
                AND depend.refobjid = referenced_type.oid
        LEFT JOIN user_type AS used_type
            ON used_type.oid IN (referenced_type.oid, referenced_type.typelem)
        LEFT JOIN pg_catalog.pg_type AS row_type
            ON
                row_type.oid IN (referenced_type.oid, referenced_type.typelem)
                AND row_type.typrelid != 0
        LEFT JOIN user_relation AS row_type_relation
            ON row_type.typrelid = row_type_relation.oid
        WHERE
            depend.classid = unmodelled.object_class
            AND depend.objid = unmodelled.object_id
            AND depend.deptype IN ('n', 'a')
            AND COALESCE(
                used_routine.reference,
                relation.reference,
                row_type_relation.reference,
                used_type.reference
            ) IS NOT null
    )::TEXT [] AS depends_on
FROM unmodelled
WHERE
    unmodelled.schema_name NOT IN ('pg_catalog', 'information_schema')
    AND unmodelled.schema_name !~ '^pg_toast'
    AND unmodelled.schema_name !~ '^pg_temp'
    AND NOT EXISTS (
        SELECT 1
        FROM extension_member AS member
        WHERE
            member.classid = unmodelled.object_class
            AND member.objid = unmodelled.object_id
    )
ORDER BY unmodelled.object_name;
