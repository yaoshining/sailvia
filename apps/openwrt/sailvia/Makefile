include $(TOPDIR)/rules.mk

PKG_NAME:=sailvia
PKG_VERSION:=0.1.0
PKG_RELEASE:=1
PKG_FILE_DEPENDS:=./src ./files
PKG_BUILD_DIR:=$(BUILD_DIR)/$(PKG_NAME)-$(PKG_VERSION)
MIHOMO_VERSION:=1.19.29
MIHOMO_FILE:=mihomo-linux-amd64-v1-v$(MIHOMO_VERSION).gz
SAILVIA_GO?=go

include $(INCLUDE_DIR)/package.mk

define Package/sailvia
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Sailvia routing service
  DEPENDS:=@TARGET_x86_64 +ca-bundle +firewall4 +ip-full +kmod-nft-tproxy +conntrack +rpcd
endef

define Package/sailvia/description
 Service, firewall lifecycle and Mihomo core for the Sailvia LuCI application.
endef

define Download/mihomo
  FILE:=$(MIHOMO_FILE)
  URL:=https://github.com/MetaCubeX/mihomo/releases/download/v$(MIHOMO_VERSION)
  HASH:=a048ecbe2dc598321f63a6fbeffa93f0c10ca6db818f64b2b83cf19ef194d73f
endef

define Build/Prepare
	$(INSTALL_DIR) $(PKG_BUILD_DIR)
	$(CP) ./src/. $(PKG_BUILD_DIR)/
endef

define Build/Compile
	cd $(PKG_BUILD_DIR) && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 \
		$(SAILVIA_GO) build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o sailvia .
	gzip -dc $(DL_DIR)/$(MIHOMO_FILE) > $(PKG_BUILD_DIR)/mihomo
endef

define Package/sailvia/install
	$(INSTALL_DIR) $(1)/etc/init.d $(1)/usr/libexec/rpcd $(1)/usr/libexec/sailvia $(1)/usr/share/licenses/sailvia
	$(INSTALL_BIN) ./files/etc/init.d/sailvia $(1)/etc/init.d/sailvia
	$(INSTALL_BIN) ./files/usr/libexec/rpcd/sailvia $(1)/usr/libexec/rpcd/sailvia
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/sailvia $(1)/usr/libexec/sailvia/sailvia
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/mihomo $(1)/usr/libexec/sailvia/mihomo
	$(INSTALL_DATA) ./files/mihomo.LICENSE $(1)/usr/share/licenses/sailvia/mihomo.LICENSE
endef

define Package/sailvia/postinst
#!/bin/sh
[ -n "$$IPKG_INSTROOT" ] || /etc/init.d/rpcd reload
exit 0
endef

define Package/sailvia/prerm
#!/bin/sh
if [ -z "$$IPKG_INSTROOT" ]; then
	/etc/init.d/sailvia stop
	/usr/libexec/sailvia/sailvia cleanup || return 1
fi
exit 0
endef

$(eval $(call Download,mihomo))
$(eval $(call BuildPackage,sailvia))
