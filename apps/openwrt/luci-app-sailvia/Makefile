include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-sailvia
PKG_VERSION:=0.1.0
PKG_RELEASE:=3

include $(INCLUDE_DIR)/package.mk

define Package/luci-app-sailvia
  SECTION:=luci
  CATEGORY:=LuCI
  SUBMENU:=3. Applications
  TITLE:=Sailvia LuCI application
  DEPENDS:=+luci-base +sailvia
  PKGARCH:=all
endef

define Build/Compile
endef

define Package/luci-app-sailvia/install
	$(INSTALL_DIR) $(1)/www
	$(CP) ./htdocs/luci-static $(1)/www/
	$(CP) ./root/usr $(1)/
endef

define Package/luci-app-sailvia/postinst
#!/bin/sh
[ -n "$$IPKG_INSTROOT" ] || rm -f /tmp/luci-indexcache /tmp/luci-indexcache.*
exit 0
endef

$(eval $(call BuildPackage,luci-app-sailvia))
