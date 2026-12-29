package database

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

type identityForeignKey struct{ TableName, Name, Definition string }

func migrateServerIdentities(db *gorm.DB, tables []identityTable) error {
	return db.Transaction(func(tx *gorm.DB) error {
		for i := range tables {
			if err := renameResourceIdentity(tx, &tables[i]); err != nil {
				return err
			}
		}
		constraints, err := identityForeignKeys(tx, tables)
		if err != nil {
			return err
		}
		for _, key := range constraints {
			if err := tx.Exec("ALTER TABLE " + quoteIdentity(tx, key.TableName) + " DROP CONSTRAINT " + quoteIdentity(tx, key.Name)).Error; err != nil {
				return err
			}
		}
		for _, table := range tables {
			if err := replaceServerIdentity(tx, table); err != nil {
				return fmt.Errorf("升级数据表 %s 失败: %w", table.name, err)
			}
		}
		for _, key := range constraints {
			if err := tx.Exec("ALTER TABLE " + quoteIdentity(tx, key.TableName) + " ADD CONSTRAINT " + quoteIdentity(tx, key.Name) + " " + key.Definition).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func identityForeignKeys(db *gorm.DB, tables []identityTable) ([]identityForeignKey, error) {
	names := make([]string, len(tables))
	for i, table := range tables {
		names[i] = table.name
	}
	var result []identityForeignKey
	err := db.Raw(`SELECT child.relname AS table_name, c.conname AS name, pg_get_constraintdef(c.oid) AS definition
   FROM pg_constraint c JOIN pg_class child ON child.oid=c.conrelid JOIN pg_namespace ns ON ns.oid=child.relnamespace
   JOIN pg_class parent ON parent.oid=c.confrelid
   WHERE c.contype='f' AND ns.nspname=current_schema() AND parent.relname IN ?`, names).Scan(&result).Error
	return result, err
}

func replaceServerIdentity(db *gorm.DB, table identityTable) error {
	quoted := quoteIdentity(db, table.name)
	uniqueName := "ux_edo_identity_" + table.name
	if !db.Migrator().HasIndex(table.name, uniqueName) {
		if err := db.Exec("CREATE UNIQUE INDEX " + quoteIdentity(db, uniqueName) + " ON " + quoted + " (" + identityColumns(db, table.keys) + ")").Error; err != nil {
			return err
		}
	}
	if !table.hasID {
		if err := db.Exec("ALTER TABLE " + quoted + " ADD COLUMN " + quoteIdentity(db, "id") + " bigint").Error; err != nil {
			return err
		}
	}
	var matches []string
	for _, key := range table.keys {
		matches = append(matches, quoted+"."+quoteIdentity(db, key)+" = numbered."+quoteIdentity(db, key))
	}
	numbered := "SELECT " + identityColumns(db, table.keys) + ", ROW_NUMBER() OVER (ORDER BY " + identityOrder(db, table) + ") AS edo_row_number FROM " + quoted
	statement := "WITH numbered AS (" + numbered + ") UPDATE " + quoted + " SET id=numbered.edo_row_number FROM numbered WHERE " + strings.Join(matches, " AND ")
	if err := db.Exec(statement).Error; err != nil {
		return err
	}
	var primary string
	if err := db.Raw("SELECT conname FROM pg_constraint WHERE contype='p' AND conrelid=to_regclass(?)", table.name).Scan(&primary).Error; err != nil {
		return err
	}
	if primary == "" {
		return fmt.Errorf("未找到原主键约束")
	}
	sequence := table.name + "_id_seq"
	if err := db.Exec("CREATE SEQUENCE IF NOT EXISTS " + quoteIdentity(db, sequence) + " OWNED BY " + quoted + ".id").Error; err != nil {
		return err
	}
	if err := db.Exec("ALTER TABLE " + quoted + " DROP CONSTRAINT " + quoteIdentity(db, primary) + ", ALTER COLUMN id SET NOT NULL, ALTER COLUMN id SET DEFAULT nextval('" + sequence + "'), ADD PRIMARY KEY (id)").Error; err != nil {
		return err
	}
	return db.Exec("SELECT setval(?::regclass, GREATEST(COALESCE(MAX(id),0),1), COALESCE(MAX(id),0)>0) FROM "+quoted, sequence).Error
}
